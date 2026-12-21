// Package sys runs system commands for the tools: plain ones, ones that need
// root through sudo, and long-running ones whose progress is streamed.
//
// The password is never handled here. When sudo has no cached credentials the
// TUI hands the terminal to `sudo -v` (see ValidateCmd), and every privileged
// step afterwards runs with `sudo -n`, which fails instead of prompting.
package sys

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Step is one command of a plan.
type Step struct {
	Desc      string   // shown to the user, in Chinese
	Args      []string // argv; Args[0] is the program
	Sudo      bool     // run through `sudo -n`
	Stdin     string   // fed to the command when non-empty
	StdinName string   // shown instead of a long Stdin in previews, e.g. "autounattend.xml"
	Optional  bool     // a failure is reported but does not stop the plan
	Progress  int64    // >0: parse progress (dd, rsync --info=progress2, wimlib) against this total
	Watch     string   // block device (e.g. "sdb") whose I/O the screen shows while the step runs, for programs that report no progress
	Expect    string   // when set, the output must contain it or the step fails
}

// String renders the step as a shell-like command line, for previews and logs.
func (s Step) String() string {
	var b strings.Builder
	if s.Stdin != "" && s.StdinName == "" {
		fmt.Fprintf(&b, "printf %q | ", s.Stdin)
	}
	if s.Sudo {
		b.WriteString("sudo ")
	}
	for i, a := range s.Args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(shellQuote(a))
	}
	if s.Stdin != "" && s.StdinName != "" {
		fmt.Fprintf(&b, " < %s", s.StdinName)
	}
	return b.String()
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '-' || r == '_' || r == '.' || r == '=' || r == ',' || r == ':' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Command builds the exec.Cmd for a step. Cancelling ctx sends SIGTERM, which
// sudo relays to the command it started (SIGKILL would leave a root dd running).
func (s Step) Command(ctx context.Context) *exec.Cmd {
	argv := s.Args
	if s.Sudo {
		argv = append([]string{"sudo", "-n", "--"}, argv...)
	}
	cmd := exec.CommandContext(ctx, Resolve(argv[0]), argv[1:]...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if s.Stdin != "" {
		cmd.Stdin = strings.NewReader(s.Stdin)
	}
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd
}

// Output runs a read-only command and returns its stdout.
func Output(name string, args ...string) (string, error) {
	cmd := exec.Command(Resolve(name), args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return string(out), fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return string(out), fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}

// sbinDirs are searched when a program is not on PATH: on some hosts the
// user's PATH leaves out the sbin directories that hold mkfs and friends.
var sbinDirs = []string{"/usr/local/sbin", "/usr/sbin", "/sbin"}

// Resolve returns the full path of a program, or the name unchanged.
func Resolve(name string) string {
	if strings.ContainsRune(name, '/') {
		return name
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range sbinDirs {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return name
}

// Have reports whether a program can be found.
func Have(name string) bool { return Resolve(name) != name || strings.ContainsRune(name, '/') }

// SudoCached reports whether sudo can run without asking for a password now.
func SudoCached() bool {
	return exec.Command("sudo", "-n", "true").Run() == nil
}

// ValidateCmd asks for the password on the real terminal and caches it.
// Run it with tea.ExecProcess so the TUI gives the terminal back meanwhile.
func ValidateCmd() *exec.Cmd {
	return exec.Command("sudo", "-v", "-p", "[instrumenta] 這個操作需要管理員權限，請輸入 %p 的密碼：")
}

// Event is reported while a plan runs.
type Event struct {
	Step     int    // index of the step
	Line     string // a line of output, if any
	Bytes    int64  // progress, for Progress steps
	Done     bool   // the step finished
	Err      error  // the step's error, when Done
	Skipped  bool   // dry run: the step was only shown
	Finished bool   // the whole plan is over (Err set if it stopped early)
}

// RunPlan runs steps in order and reports through emit. With dryRun the
// privileged steps are only reported, never run; unprivileged steps also stay
// unrun so a dry run changes nothing at all.
func RunPlan(ctx context.Context, steps []Step, dryRun bool, emit func(Event)) {
	if !dryRun && anySudo(steps) {
		stop := keepSudo(ctx, SudoRefresh)
		defer stop()
	}
	for i, s := range steps {
		if dryRun {
			emit(Event{Step: i, Line: "[dry-run] " + s.String(), Done: true, Skipped: true})
			continue
		}
		err := runStep(ctx, i, s, emit)
		emit(Event{Step: i, Done: true, Err: err})
		if err != nil && !s.Optional {
			emit(Event{Finished: true, Err: fmt.Errorf("%s：%w", s.Desc, err)})
			return
		}
		if ctx.Err() != nil {
			emit(Event{Finished: true, Err: fmt.Errorf("已取消")})
			return
		}
	}
	emit(Event{Finished: true})
}

// SudoRefresh is how often a running plan renews sudo's timestamp. sudo
// forgets the password after 15 minutes by default, and a long copy
// would otherwise leave the next step without it.
var SudoRefresh = 4 * time.Minute

func anySudo(steps []Step) bool {
	for _, s := range steps {
		if s.Sudo {
			return true
		}
	}
	return false
}

// keepSudo renews sudo's timestamp until stop is called. "sudo -n -v"
// never asks for a password: once it has lapsed, nothing happens.
func keepSudo(ctx context.Context, every time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = exec.CommandContext(ctx, "sudo", "-n", "-v").Run()
			}
		}
	}()
	return cancel
}

func runStep(ctx context.Context, i int, s Step, emit func(Event)) error {
	cmd := s.Command(ctx)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	done := make(chan struct{})
	var tail []string
	var all strings.Builder
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Split(scanCRLF)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if s.Progress > 0 {
				if n, ok := ParseProgress(line, s.Progress); ok {
					emit(Event{Step: i, Bytes: n})
					continue
				}
			}
			all.WriteString(line + "\n")
			tail = append(tail, line)
			if len(tail) > 5 {
				tail = tail[1:]
			}
			emit(Event{Step: i, Line: line})
		}
	}()
	err := cmd.Wait()
	pw.Close()
	<-done
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("已取消")
	}
	if err != nil && len(tail) > 0 {
		return fmt.Errorf("%w（%s）", err, tail[len(tail)-1])
	}
	if err == nil && s.Expect != "" && !strings.Contains(all.String(), s.Expect) {
		got := strings.TrimSpace(all.String())
		if got == "" {
			got = "沒有輸出"
		}
		return fmt.Errorf("預期看到「%s」，實際是：%s", s.Expect, got)
	}
	return err
}

// scanCRLF splits on \n and on \r, so dd's in-place progress lines come
// through one at a time.
func scanCRLF(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

var (
	// rsync --info=progress2: "  1,234,567  12%   45.67MB/s    0:01:23 (xfr#12, to-chk=100/1000)"
	reRsync = regexp.MustCompile(`^([\d,]+)\s+(\d+)%\s`)
	// wimlib-imagex: "... 1234 MiB of 7677 MiB (16%) written"
	reWimlib = regexp.MustCompile(`\d+ \S*B of \d+ \S*B \((\d+)%\)`)
)

// ParseProgress reads the bytes done from a progress line of dd, rsync
// or wimlib-imagex; total turns a percentage into bytes.
func ParseProgress(line string, total int64) (int64, bool) {
	if n, ok := ParseDDBytes(line); ok {
		return n, true
	}
	if m := reRsync.FindStringSubmatch(line); m != nil {
		n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
		return n, err == nil
	}
	if m := reWimlib.FindStringSubmatch(line); m != nil {
		pct, _ := strconv.ParseInt(m[1], 10, 64)
		return total * pct / 100, true
	}
	return 0, false
}

// ParseDDBytes reads the byte count from a dd status line such as
// "123456 bytes (123 kB, 121 KiB) copied, 1 s, 123 kB/s".
func ParseDDBytes(line string) (int64, bool) {
	f := strings.Fields(line)
	if len(f) < 2 || (f[1] != "bytes" && f[1] != "byte") {
		return 0, false
	}
	var n int64
	if _, err := fmt.Sscan(f[0], &n); err != nil {
		return 0, false
	}
	return n, true
}

// installScript runs apt-get in the real terminal and waits for Enter, so
// the user can read the result before the screen comes back.
const installScript = `printf '\n[instrumenta] 安裝 %s\n\n' "$*"
if sudo -p '[instrumenta] 安裝套件需要管理員權限，請輸入 %p 的密碼：' apt-get install -y "$@"; then
  rc=0; printf '\n✓ 安裝完成。'
else
  rc=$?; printf '\n✗ 安裝失敗（代碼 %s）。' "$rc"
fi
printf '按 Enter 回到 instrumenta…'
read -r _
exit "$rc"`

// CanInstall reports whether packages can be installed with apt-get.
func CanInstall() bool { return Have("apt-get") }

// InstallCmd installs packages with apt-get. Run it with tea.ExecProcess:
// it uses the real terminal for the sudo password and apt's output, then
// waits for Enter.
func InstallCmd(pkgs []string) *exec.Cmd {
	return exec.Command("bash", append([]string{"-c", installScript, "instrumenta-install"}, pkgs...)...)
}

package usb

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Holder is a process that keeps a mount busy.
type Holder struct {
	PID  int
	Name string // command name
	TTY  string // e.g. "pts/6", "" when none
	How  string // "cwd" (its working directory is inside) or "file" (an open file is)
	Path string // the directory or file inside the mount
}

// ProcRoot is where /proc is read; tests point it elsewhere.
var ProcRoot = "/proc"

// Holders finds the processes that keep mount busy: those whose working
// directory or open files are inside it. Without root only the user's own
// processes can be inspected, which is where the usual culprit, a shell
// left inside the drive, lives.
func Holders(mount string) []Holder {
	mount = filepath.Clean(mount)
	inside := func(p string) bool { return p == mount || strings.HasPrefix(p, mount+"/") }
	ents, _ := os.ReadDir(ProcRoot)
	var out []Holder
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join(ProcRoot, e.Name())
		h := Holder{PID: pid}
		if cwd, err := os.Readlink(filepath.Join(dir, "cwd")); err == nil && inside(cwd) {
			h.How, h.Path = "cwd", cwd
		} else if fds, err := os.ReadDir(filepath.Join(dir, "fd")); err == nil {
			for _, fd := range fds {
				if t, err := os.Readlink(filepath.Join(dir, "fd", fd.Name())); err == nil && inside(t) {
					h.How, h.Path = "file", t
					break
				}
			}
		}
		if h.How == "" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
			h.Name = strings.TrimSpace(string(b))
		}
		if t, err := os.Readlink(filepath.Join(dir, "fd", "0")); err == nil && strings.HasPrefix(t, "/dev/") &&
			(strings.HasPrefix(t, "/dev/pts/") || strings.HasPrefix(t, "/dev/tty")) {
			h.TTY = strings.TrimPrefix(t, "/dev/")
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// Describe renders a holder for the user.
func (h Holder) Describe() string {
	where := ""
	if h.TTY != "" {
		where = "，終端機 " + h.TTY
	}
	if h.How == "cwd" {
		return fmt.Sprintf("%s（pid %d%s）停在 %s 裡", h.Name, h.PID, where, h.Path)
	}
	return fmt.Sprintf("%s（pid %d%s）開著 %s", h.Name, h.PID, where, h.Path)
}

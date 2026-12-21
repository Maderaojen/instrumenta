package sys

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDDBytes(t *testing.T) {
	cases := map[string]int64{
		"1048576000 bytes (1.0 GB, 1000 MiB) copied, 5 s, 210 MB/s": 1048576000,
		"512 bytes copied, 0.001 s, 512 kB/s":                       512,
	}
	for line, want := range cases {
		if n, ok := ParseDDBytes(line); !ok || n != want {
			t.Errorf("%q = %d, %v", line, n, ok)
		}
	}
	for _, line := range []string{"250+0 records in", "dd: error reading '/dev/sda': Input/output error", ""} {
		if _, ok := ParseDDBytes(line); ok {
			t.Errorf("%q parsed as progress", line)
		}
	}
}

func TestStepString(t *testing.T) {
	s := Step{Args: []string{"mkfs.exfat", "-L", "my usb", "/dev/sdc1"}, Sudo: true}
	if got := s.String(); got != "sudo mkfs.exfat -L 'my usb' /dev/sdc1" {
		t.Errorf("got %s", got)
	}
}

func TestDryRunRunsNothing(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "touched")
	steps := []Step{
		{Desc: "a", Args: []string{"touch", marker}},
		{Desc: "b", Args: []string{"touch", marker}, Sudo: true},
	}
	var lines []string
	RunPlan(context.Background(), steps, true, func(e Event) {
		if e.Line != "" {
			lines = append(lines, e.Line)
		}
	})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("dry run ran a command")
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "[dry-run] sudo touch") {
		t.Errorf("lines = %q", lines)
	}
}

// dd's progress comes through the same path a privileged dd's does.
func TestRunPlanProgressAndFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, make([]byte, 3<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := []Step{
		{Desc: "copy", Args: []string{"dd", "if=" + src, "of=" + filepath.Join(dir, "dst"), "bs=1M", "status=progress"}, Progress: 3 << 20},
		{Desc: "optional failure", Args: []string{"false"}, Optional: true},
		{Desc: "hard failure", Args: []string{"ls", filepath.Join(dir, "missing")}},
		{Desc: "never", Args: []string{"touch", filepath.Join(dir, "never")}},
	}
	var events []Event
	RunPlan(context.Background(), steps, false, func(e Event) { events = append(events, e) })
	last := events[len(events)-1]
	if !last.Finished || last.Err == nil || !strings.Contains(last.Err.Error(), "hard failure") {
		t.Fatalf("last event = %+v", last)
	}
	if _, err := os.Stat(filepath.Join(dir, "never")); err == nil {
		t.Error("a step after a failure ran")
	}
	var maxBytes int64
	for _, e := range events {
		if e.Step == 0 && e.Bytes > maxBytes {
			maxBytes = e.Bytes
		}
	}
	if maxBytes != 3<<20 {
		t.Errorf("progress reached %d bytes, want %d", maxBytes, 3<<20)
	}
}

func TestExpect(t *testing.T) {
	run := func(s Step) error {
		var last Event
		RunPlan(context.Background(), []Step{s}, false, func(e Event) { last = e })
		return last.Err
	}
	if err := run(Step{Desc: "ok", Args: []string{"echo", "exfat"}, Expect: "exfat"}); err != nil {
		t.Errorf("matching output failed: %v", err)
	}
	if err := run(Step{Desc: "empty", Args: []string{"true"}, Expect: "exfat"}); err == nil {
		t.Error("blkid finding nothing must fail the plan")
	}
}

func TestResolveFindsSbin(t *testing.T) {
	if p := Resolve("sh"); !strings.HasPrefix(p, "/") {
		t.Errorf("Resolve(sh) = %s", p)
	}
	if Have("definitely-not-a-program-xyz") {
		t.Error("Have found a missing program")
	}
}

func TestParseProgress(t *testing.T) {
	cases := []struct {
		line  string
		total int64
		want  int64
		ok    bool
	}{
		{"123456 bytes (123 kB, 121 KiB) copied, 1 s, 123 kB/s", 0, 123456, true},
		{"1,234,567,890  12%   45.67MB/s    0:01:23 (xfr#12, to-chk=100/1000)", 0, 1234567890, true},
		{"0   0%    0.00kB/s    0:00:00", 0, 0, true},
		{`Writing "install.swm" (part 1 of 3): 1234 MiB of 7677 MiB (16%) written`, 1000, 160, true},
		{"Archiving file data: 3 GiB of 7 GiB (42%) done", 100, 42, true},
		{"sending incremental file list", 100, 0, false},
		{"Splitting WIM", 100, 0, false},
	}
	for _, c := range cases {
		got, ok := ParseProgress(c.line, c.total)
		if got != c.want || ok != c.ok {
			t.Errorf("%q = %d, %v; want %d, %v", c.line, got, ok, c.want, c.ok)
		}
	}
}

func TestStdinName(t *testing.T) {
	s := Step{Args: []string{"dd", "of=/x/autounattend.xml", "status=none"}, Sudo: true, Stdin: "<xml>\n<a/>\n", StdinName: "autounattend.xml"}
	if got := s.String(); got != "sudo dd of=/x/autounattend.xml status=none < autounattend.xml" {
		t.Errorf("String = %q", got)
	}
}

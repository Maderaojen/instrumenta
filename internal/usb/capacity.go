package usb

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

// CapacityTestPlan checks that the drive really holds what it announces.
// Counterfeit drives report, say, 64 GB on 8 GB of flash: writes past the
// real size are silently lost. f3probe writes test blocks across the
// drive and reads them back; by default it saves the blocks it touches
// and puts them back, so data survives unless the run is cut short.
func CapacityTestPlan(d Disk) ([]sys.Step, error) {
	if err := writable(d); err != nil {
		return nil, err
	}
	steps := UnmountPlan(d)
	return append(steps, sys.Step{
		Desc: "寫入測試區塊再讀回，確認真實容量",
		Args: []string{"f3probe", "--time-ops", d.Path},
		Sudo: true,
		// f3probe prints nothing until it is done: show the drive's I/O instead.
		Watch: d.Name,
	}), nil
}

// IOStat returns the bytes read from and written to a block device since
// it appeared, from /sys/block/<name>/stat.
func IOStat(name string) (read, written int64, err error) {
	b, err := os.ReadFile(filepath.Join(SysRoot, "block", name, "stat"))
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(string(b))
	if len(f) < 7 {
		return 0, 0, fmt.Errorf("%s: unexpected stat %q", name, b)
	}
	r, err1 := strconv.ParseInt(f[2], 10, 64) // sectors read
	w, err2 := strconv.ParseInt(f[6], 10, 64) // sectors written
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("%s: unexpected stat %q", name, b)
	}
	return r * 512, w * 512, nil // stat counts 512-byte sectors whatever the device's
}

// Verdict is f3probe's conclusion.
type Verdict int

const (
	VerdictUnknown Verdict = iota
	VerdictReal            // the drive holds what it announces
	VerdictFake            // less flash than announced
	VerdictDamaged         // the drive does not keep data reliably
)

// CapacityResult is what f3probe found.
type CapacityResult struct {
	Verdict   Verdict
	Kind      string // f3probe's type for a fake, e.g. "limbo"
	Usable    string // e.g. "7.86 GB"
	Announced string
	LastSec   int64  // last usable sector, for f3fix; 0 unknown
	Fix       string // the f3fix command f3probe suggests
	Time      string // probe time
}

var (
	reUsable    = regexp.MustCompile(`\*Usable\* size:\s*([0-9.]+ \S+)`)
	reAnnounced = regexp.MustCompile(`Announced size:\s*([0-9.]+ \S+)`)
	reFix       = regexp.MustCompile(`f3fix --last-sec=(\d+) \S+`)
	reKind      = regexp.MustCompile(`counterfeit of type (\S+)`)
	reTime      = regexp.MustCompile(`Probe time:\s*(.+)`)
)

// ParseF3Probe reads f3probe's report.
func ParseF3Probe(out string) CapacityResult {
	var r CapacityResult
	switch {
	case strings.Contains(out, "is the real thing"):
		r.Verdict = VerdictReal
	case strings.Contains(out, "is a counterfeit"):
		r.Verdict = VerdictFake
	case strings.Contains(out, "is damaged"):
		r.Verdict = VerdictDamaged
	}
	if m := reKind.FindStringSubmatch(out); m != nil {
		r.Kind = m[1]
	}
	if m := reUsable.FindStringSubmatch(out); m != nil {
		r.Usable = m[1]
	}
	if m := reAnnounced.FindStringSubmatch(out); m != nil {
		r.Announced = m[1]
	}
	if m := reFix.FindStringSubmatch(out); m != nil {
		r.Fix = m[0]
		r.LastSec, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if m := reTime.FindStringSubmatch(out); m != nil {
		r.Time = strings.TrimSpace(m[1])
	}
	return r
}

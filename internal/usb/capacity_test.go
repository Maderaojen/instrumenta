package usb

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const f3Real = `F3 probe 8.0
Copyright (C) 2010 Digirati Internet LTDA.
This is free software; see the source for copying conditions.

WARNING: Probing normally takes from a few seconds to 15 minutes, but
         it can take longer. Please be patient.

Good news: The device ` + "`/dev/sdb'" + ` is the real thing

Device geometry:
	         *Usable* size: 58.45 GB (122572800 blocks)
	        Announced size: 58.45 GB (122572800 blocks)
	                Module: 64.00 GB (2^36 Bytes)
	Approximate cache size: 0.00 Byte (0 blocks), need-reset=no
	   Physical block size: 512.00 Byte (2^9 Bytes)

Probe time: 1'13"
`

const f3Fake = `F3 probe 8.0

Bad news: The device ` + "`/dev/sdb'" + ` is a counterfeit of type limbo

You can "fix" this device using the following command:
f3fix --last-sec=16477878 /dev/sdb

Device geometry:
	         *Usable* size: 7.86 GB (16477879 blocks)
	        Announced size: 58.45 GB (122572800 blocks)
	                Module: 64.00 GB (2^36 Bytes)

Probe time: 2'07"
`

func TestParseF3Probe(t *testing.T) {
	r := ParseF3Probe(f3Real)
	if r.Verdict != VerdictReal || r.Usable != "58.45 GB" || r.Announced != "58.45 GB" || r.Time != `1'13"` {
		t.Errorf("real = %+v", r)
	}
	r = ParseF3Probe(f3Fake)
	if r.Verdict != VerdictFake || r.Kind != "limbo" || r.Usable != "7.86 GB" || r.LastSec != 16477878 || r.Fix != "f3fix --last-sec=16477878 /dev/sdb" {
		t.Errorf("fake = %+v", r)
	}
	if ParseF3Probe("f3probe: cannot open").Verdict != VerdictUnknown {
		t.Error("garbage gave a verdict")
	}
}

func TestCapacityTestPlan(t *testing.T) {
	d := Disk{Name: "sdb", Path: "/dev/sdb", Size: 62 << 30,
		Parts: []Partition{{Name: "sdb1", Path: "/dev/sdb1", Mounts: []string{"/media/user/X"}}}}
	steps, err := CapacityTestPlan(d)
	if err != nil {
		t.Fatal(err)
	}
	last := steps[len(steps)-1]
	if last.String() != "sudo f3probe --time-ops /dev/sdb" || !strings.HasPrefix(steps[0].String(), "sudo umount") {
		t.Errorf("plan = %v", steps)
	}
	for _, s := range steps {
		if strings.Contains(s.String(), "--destructive") {
			t.Error("must keep data: no --destructive")
		}
	}
	d.ReadOnly = true
	if _, err := CapacityTestPlan(d); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only drive: %v", err)
	}
}

func TestIOStat(t *testing.T) {
	old := SysRoot
	defer func() { SysRoot = old }()
	SysRoot = t.TempDir()
	dir := SysRoot + "/block/sdb"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dir+"/stat", []byte("    8825     1530  1864943   172320     8149      905  1853683   232667        2   218856   404988        0        0        0        0        0        0\n"), 0o644)
	r, w, err := IOStat("sdb")
	if err != nil || r != 1864943*512 || w != 1853683*512 {
		t.Errorf("IOStat = %d, %d, %v", r, w, err)
	}
	if _, _, err := IOStat("sdz"); err == nil {
		t.Error("missing device gave no error")
	}
}

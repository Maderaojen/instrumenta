package usbui

import (
	"strings"
	"testing"
	"time"
)

func TestIOLine(t *testing.T) {
	w := ioWatch{dev: "sdb", ok: true, base: [2]int64{1 << 30, 0}, last: [2]int64{1<<30 + 300<<20, 120 << 20}, rate: [2]float64{12 << 20, 4 << 20}}
	s := ioLine(w, time.Now().Add(-95*time.Second))
	t.Log(s)
	for _, want := range []string{"讀 300", "寫 120", "/s", "1:35"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q lacks %q", s, want)
		}
	}
}

func TestTrimCommon(t *testing.T) {
	got := trimCommon([]string{"Windows 11 家用版", "Windows 11 專業版", "Windows 11 專業工作站版"})
	if strings.Join(got, ",") != "家用版,專業版,專業工作站版" {
		t.Errorf("got %q", got)
	}
	if got := trimCommon([]string{"Windows 11 Pro", "Windows 11 Pro N"}); got[1] != "Pro N" {
		t.Errorf("shared word: %q", got)
	}
	if got := trimCommon([]string{"Pro"}); got[0] != "Pro" {
		t.Errorf("single: %q", got)
	}
}

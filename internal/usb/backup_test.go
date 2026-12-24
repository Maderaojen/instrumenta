package usb

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackup(t *testing.T) {
	src := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("影片/a.mp4", "12345")
	write("doc.docx", "abc")
	write("._doc.docx", "mac junk")
	write(".Spotlight-V100/store", "mac junk")
	write("lost+found/x", "fsck")
	old := time.Date(2024, 3, 24, 12, 0, 0, 0, time.UTC)
	os.Chtimes(filepath.Join(src, "doc.docx"), old, old)
	locked := filepath.Join(src, "locked")
	write("locked", "secret")
	os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o644)

	b, f, err := Measure(context.Background(), src)
	if err != nil || f != 3 || b != 14 {
		t.Errorf("Measure = %d bytes, %d files, %v; want 14, 3 (the locked file has a size; junk and lost+found do not count)", b, f, err)
	}

	dst := filepath.Join(t.TempDir(), "out")
	r, err := Backup(context.Background(), src, dst, func(BackupProgress) {})
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 2 || r.Bytes != 8 {
		t.Errorf("copied %d files, %d bytes; want 2, 8", r.Files, r.Bytes)
	}
	if os.Getuid() != 0 && len(r.Failed) != 1 {
		t.Errorf("failed = %q; want the unreadable file listed", r.Failed)
	}
	for _, gone := range []string{"._doc.docx", ".Spotlight-V100", "lost+found"} {
		if _, err := os.Stat(filepath.Join(dst, gone)); err == nil {
			t.Errorf("%s was copied", gone)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "影片/a.mp4")); string(got) != "12345" {
		t.Errorf("content = %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "doc.docx")); !fi.ModTime().Equal(old) {
		t.Errorf("mtime = %v, want %v", fi.ModTime(), old)
	}
}

func TestBackupDir(t *testing.T) {
	now := time.Date(2026, 12, 21, 7, 30, 0, 0, time.Local)
	if got := BackupDir("/home/user/Documents", "DATA", now); got != "/home/user/Documents/DATA-20261221-073000" {
		t.Errorf("got %s", got)
	}
	if got := BackupDir("/home/user/Documents", "", now); got != "/home/user/Documents/usb-20261221-073000" {
		t.Errorf("got %s", got)
	}
}

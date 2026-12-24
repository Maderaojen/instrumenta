package usb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDocumentsDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if got := DocumentsDir(home); got != home+"/Documents" {
		t.Errorf("nothing set: %s", got)
	}
	os.MkdirAll(home+"/.config", 0o755)
	for set, want := range map[string]string{"$HOME/文件": home + "/文件", "$HOME/": home + "/Documents", "/data/docs": "/data/docs"} {
		os.WriteFile(home+"/.config/user-dirs.dirs", []byte("# x\nXDG_DOWNLOAD_DIR=\"$HOME/d\"\nXDG_DOCUMENTS_DIR=\""+set+"\"\n"), 0o644)
		if got := DocumentsDir(home); got != want {
			t.Errorf("%s: %s, want %s", set, got, want)
		}
	}
}

func TestExpandDir(t *testing.T) {
	for typed, want := range map[string]string{"~": "/home/user", "~/a/": "/home/user/a", "b c": "/home/user/b c", " /x/../y ": "/y", "~other": "/home/user/~other"} {
		if got := ExpandDir("/home/user", typed); got != want {
			t.Errorf("%q = %s, want %s", typed, got, want)
		}
	}
	for dir, want := range map[string]string{"/home/user": "~", "/home/user/a": "~/a", "/home/user2/a": "/home/user2/a"} {
		if got := ShortDir("/home/user", dir); got != want {
			t.Errorf("%s = %s, want %s", dir, got, want)
		}
	}
}

func TestCheckBackupPlace(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(d+"/usb/in", 0o755)
	os.MkdirAll(d+"/usb2", 0o755)
	os.WriteFile(d+"/file", nil, 0o644)
	os.Symlink(d+"/usb/in", d+"/link")
	for dir, ok := range map[string]bool{"/usb2": true, "/new/deep": true, "/usb": false, "/usb/in/new": false, "/link/x": false, "/file": false, "/file/x": false} {
		if err := CheckBackupPlace(d+"/usb", d+dir); (err == nil) != ok {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if _, err := os.Stat(d + "/new"); err == nil {
		t.Error("checking created a folder")
	}
}

func TestCompleteDir(t *testing.T) {
	home := t.TempDir()
	for _, n := range []string{"Documents", "Downloads", "備份一", "備份二", ".config"} {
		os.MkdirAll(filepath.Join(home, n), 0o755)
	}
	os.WriteFile(home+"/Doc.txt", nil, 0o644)
	for typed, want := range map[string]string{"~": "~/", "~/D": "~/Do", "~/Doc": "~/Documents/", "~/備": "~/備份", "~/x": "~/x", "~/.c": "~/.config/", "~/no/x": "~/no/x"} {
		if got := CompleteDir(home, typed); got != want {
			t.Errorf("%s = %s, want %s", typed, got, want)
		}
	}
}

func TestBackupPlaceIsRemembered(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if got := BackupPlace(home); got != home+"/Documents" {
		t.Errorf("the first time: %s", got)
	}
	if err := RememberBackupPlace(home, "/data/usb"); err != nil {
		t.Fatal(err)
	}
	if got := BackupPlace(home); got != "/data/usb" {
		t.Errorf("the second time: %s", got)
	}
	os.WriteFile(home+"/.config/instrumenta/usb.json", []byte("{broken"), 0o644)
	if got := BackupPlace(home); got != home+"/Documents" {
		t.Errorf("a broken file: %s", got)
	}
}

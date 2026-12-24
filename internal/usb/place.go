package usb

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func configDir(home string) string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".config")
}

// DocumentsDir is the user's documents folder as the desktop names it, or
// ~/Documents where none is set (a server).
func DocumentsDir(home string) string {
	b, _ := os.ReadFile(filepath.Join(configDir(home), "user-dirs.dirs"))
	for _, line := range strings.Split(string(b), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "XDG_DOCUMENTS_DIR=")
		if !ok {
			continue
		}
		dir := filepath.Clean(strings.Replace(strings.Trim(v, `"`), "$HOME", home, 1))
		// The home folder itself means "no documents folder" there.
		if filepath.IsAbs(dir) && dir != filepath.Clean(home) {
			return dir
		}
	}
	return filepath.Join(home, "Documents")
}

// ExpandDir is the folder a person typed: ~ is home, and so is where a
// relative path starts.
func ExpandDir(home, typed string) string {
	typed = strings.TrimSpace(typed)
	if typed == "~" || strings.HasPrefix(typed, "~/") {
		typed = home + typed[1:]
	}
	if !filepath.IsAbs(typed) {
		typed = filepath.Join(home, typed)
	}
	return filepath.Clean(typed)
}

// ShortDir writes a folder with ~ for home.
func ShortDir(home, dir string) string {
	if dir == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(dir, home+"/"); ok {
		return "~/" + rest
	}
	return dir
}

// ExistingDir is dir, or the nearest folder above it that exists.
func ExistingDir(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || dir == filepath.Dir(dir) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}

// CheckBackupPlace reports why a backup of the drive mounted at src cannot go
// into dir. It creates nothing.
func CheckBackupPlace(src, dir string) error {
	at := ExistingDir(dir)
	if fi, err := os.Stat(at); err != nil || !fi.IsDir() {
		return errors.New("「" + at + "」不是資料夾")
	}
	real, err := filepath.EvalSymlinks(at)
	if err != nil {
		return err
	}
	if s, err := filepath.EvalSymlinks(src); err == nil {
		src = s
	}
	if real == src || strings.HasPrefix(real, src+"/") {
		return errors.New("這個位置在要備份的隨身碟上，請選別的位置")
	}
	return nil
}

// CompleteDir extends a typed path as far as the folders on disk agree.
func CompleteDir(home, typed string) string {
	if typed == "~" {
		return "~/"
	}
	dir, start := filepath.Split(typed)
	entries, err := os.ReadDir(ExpandDir(home, dir))
	if err != nil {
		return typed
	}
	var found []string
	for _, e := range entries {
		hidden := strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(start, ".")
		if hidden || !strings.HasPrefix(e.Name(), start) {
			continue
		}
		if fi, err := os.Stat(filepath.Join(ExpandDir(home, dir), e.Name())); err == nil && fi.IsDir() {
			found = append(found, e.Name())
		}
	}
	switch len(found) {
	case 0:
		return typed
	case 1:
		return dir + found[0] + "/"
	}
	common := []rune(found[0])
	for _, f := range found[1:] {
		r, n := []rune(f), 0
		for n < len(common) && n < len(r) && common[n] == r[n] {
			n++
		}
		common = common[:n]
	}
	return dir + string(common)
}

// settings is what the USB tool remembers between runs.
type settings struct {
	Version   int    `json:"version"`
	BackupDir string `json:"backup_dir"`
}

func settingsFile(home string) string {
	return filepath.Join(configDir(home), "instrumenta", "usb.json")
}

// BackupPlace is the folder the last backup went into, or the documents
// folder the first time.
func BackupPlace(home string) string {
	var s settings
	if b, err := os.ReadFile(settingsFile(home)); err == nil && json.Unmarshal(b, &s) == nil && filepath.IsAbs(s.BackupDir) {
		return s.BackupDir
	}
	return DocumentsDir(home)
}

// RememberBackupPlace keeps dir for the next backup.
func RememberBackupPlace(home, dir string) error {
	b, err := json.MarshalIndent(settings{Version: 1, BackupDir: dir}, "", "  ")
	if err != nil {
		return err
	}
	file := settingsFile(home)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

package usbui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Maderaojen/instrumenta/internal/usb"
)

func backupScreen(t *testing.T, home, src string) *Model {
	t.Helper()
	m := New(false).(*Model)
	m.home = home
	m.backupConfirm(usb.Partition{Name: "sdx1", Path: "/dev/sdx1", Label: "DATA"}, src)
	return m
}

func typeIn(m *Model, s string) {
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if s != "" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	}
}

func finish(m *Model, cmd tea.Cmd) {
	for i := 0; cmd != nil && !m.run.finished && i < 100; i++ {
		_, cmd = m.Update(cmd())
	}
}

// The place is shown before anything is copied, can be changed, and is there
// again the next time.
func TestBackupPlace(t *testing.T) {
	home, src := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if err := os.WriteFile(filepath.Join(src, "photo.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}

	m := backupScreen(t, home, src)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "存到  ~/Documents") || !strings.Contains(v, "~/Documents/DATA-") {
		t.Errorf("the first place is not the documents folder:\n%s", v)
	}
	if _, err := os.Stat(home + "/Documents"); err == nil {
		t.Error("a folder is made before the backup starts")
	}

	typeIn(m, src+"/inside")
	if _, cmd := m.Update(enter); cmd != nil || m.scr != scrConfirm || !strings.Contains(m.conf.err, "要備份的隨身碟上") {
		t.Errorf("a place on the drive itself is taken: %q", m.conf.err)
	}

	typeIn(m, "~/我的 備份")
	_, cmd := m.Update(enter)
	finish(m, cmd)
	got, _ := filepath.Glob(home + "/我的 備份/DATA-*/photo.jpg")
	if len(got) != 1 {
		t.Fatalf("not copied to the chosen place: %v %v", got, m.run.err)
	}

	m = backupScreen(t, home, src)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "存到  ~/我的 備份") {
		t.Errorf("the place is not remembered:\n%s", v)
	}
	typeIn(m, "") // an emptied box means the documents folder
	if got := m.backupPlace(); got != home+"/Documents" {
		t.Errorf("empty = %s", got)
	}
}

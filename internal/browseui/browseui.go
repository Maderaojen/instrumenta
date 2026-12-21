// Package browseui is a file browser: folders page by page, files opened
// in the preview (text pager or picture gallery). It knows nothing about
// drives; the USB tool opens it on a mount point, `instrumenta view` on
// any folder.
package browseui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Maderaojen/instrumenta/internal/preview"
	"github.com/Maderaojen/instrumenta/internal/previewui"
	"github.com/Maderaojen/instrumenta/internal/tui"
)

// CloseMsg tells the parent the user left the browser.
type CloseMsg struct{}

type entry struct {
	name string
	dir  bool
	link bool
	size int64
	mod  time.Time
}

// Model is the browser.
type Model struct {
	root  string // the user cannot go above it
	dir   string
	title string // e.g. "sdc1 DATA"
	dry   bool
	w, h  int

	entries  []entry
	list     tui.List
	err      error
	hidden   bool
	dirBytes int64
	flash    string

	pv *previewui.Model // the open preview, if any
}

// New opens a browser on root. title names what is browsed.
func New(root, title string, dryRun bool, w, h int) *Model {
	root = filepath.Clean(root)
	m := &Model{root: root, dir: root, title: title, dry: dryRun, w: w, h: h}
	m.load()
	return m
}

// Select moves the cursor to name in the current folder.
func (m *Model) Select(name string) {
	for i, e := range m.entries {
		if e.name == name {
			m.list.Cursor = i
		}
	}
	m.list.Height = m.rows()
	m.list.Clamp()
}

// OpenSelected previews the entry under the cursor, as enter does.
func (m *Model) OpenSelected() tea.Cmd { return m.enter() }

func (m *Model) Init() tea.Cmd { return nil }

func (m *Model) load() {
	m.entries, m.err, m.dirBytes = nil, nil, 0
	des, err := os.ReadDir(m.dir)
	if err != nil {
		m.err = err
	}
	for _, de := range des {
		name := de.Name()
		if !m.hidden && strings.HasPrefix(name, ".") {
			continue
		}
		e := entry{name: name, dir: de.IsDir(), link: de.Type()&os.ModeSymlink != 0}
		if fi, err := de.Info(); err == nil {
			e.size, e.mod = fi.Size(), fi.ModTime()
			if !e.dir {
				m.dirBytes += e.size
			}
		}
		// A link to a folder opens like a folder.
		if e.link {
			if fi, err := os.Stat(filepath.Join(m.dir, name)); err == nil && fi.IsDir() {
				e.dir = true
			}
		}
		m.entries = append(m.entries, e)
	}
	sort.SliceStable(m.entries, func(i, j int) bool {
		if m.entries[i].dir != m.entries[j].dir {
			return m.entries[i].dir
		}
		return strings.ToLower(m.entries[i].name) < strings.ToLower(m.entries[j].name)
	})
	m.list = tui.List{N: len(m.entries), Height: m.rows()}
}

func (m *Model) path(e entry) string { return filepath.Join(m.dir, e.name) }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.w, m.h = ws.Width, ws.Height
	}
	// An open preview owns the screen.
	if m.pv != nil {
		if _, ok := msg.(previewui.CloseMsg); ok {
			m.pv = nil
			return m, nil
		}
		_, cmd := m.pv.Update(msg)
		return m, cmd
	}
	switch msg := msg.(type) {
	case previewui.GalleryDoneMsg:
		// Leave the cursor on the picture the gallery ended on.
		m.Select(filepath.Base(msg.Path))
		if msg.Err != nil {
			m.flash = tui.Bad.Render("圖片檢視器：" + msg.Err.Error())
		}
		return m, nil
	case tea.MouseMsg:
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			m.list.Move("up")
		case tea.MouseButtonWheelDown:
			m.list.Move("down")
		}
		return m, nil
	case tea.KeyMsg:
		return m, m.key(msg.String())
	}
	return m, nil
}

func (m *Model) key(key string) tea.Cmd {
	m.flash = ""
	m.list.Height = m.rows()
	switch key {
	case "esc", "q":
		return func() tea.Msg { return CloseMsg{} }
	case "enter", "right", "l":
		return m.enter()
	case "left", "h", "backspace":
		if m.dir == m.root {
			return nil
		}
		prev := filepath.Base(m.dir)
		m.dir = filepath.Dir(m.dir)
		m.load()
		m.Select(prev)
	case ".":
		m.hidden = !m.hidden
		m.load()
	case "r":
		name := ""
		if len(m.entries) > 0 {
			name = m.entries[m.list.Cursor].name
		}
		m.load()
		m.Select(name)
		m.flash = tui.Good.Render("已重新整理")
	default:
		m.list.Move(key)
	}
	return nil
}

func (m *Model) enter() tea.Cmd {
	if len(m.entries) == 0 {
		return nil
	}
	e := m.entries[m.list.Cursor]
	if e.dir {
		m.dir = m.path(e)
		m.load()
		return nil
	}
	return m.openFile(m.path(e))
}

// openFile previews a file: pictures in the full-screen gallery (the
// folder's other files reachable with ← →), everything else in the pager.
func (m *Model) openFile(path string) tea.Cmd {
	f, err := preview.Stat(path)
	if err != nil {
		m.flash = tui.Bad.Render("無法開啟：" + err.Error())
		return nil
	}
	if preview.IsImage(f) && len(preview.MissingDeps(preview.Find(f).Deps())) == 0 {
		var paths []string
		idx := 0
		for _, e := range m.entries {
			if e.dir {
				continue
			}
			if m.path(e) == path {
				idx = len(paths)
			}
			paths = append(paths, m.path(e))
		}
		return previewui.NewGallery(paths, idx).Cmd()
	}
	pv, cmd := previewui.Open(path, m.dry, m.w, m.h)
	m.pv = pv
	return cmd
}

func (m *Model) rows() int {
	n := m.h - 7 // title, where, info, blank, flash, footer, spare
	if n < 3 {
		n = 3
	}
	return n
}

// --- view --------------------------------------------------------------------

func (m *Model) View() string {
	if m.pv != nil {
		return m.pv.View()
	}
	m.list.Height = m.rows()
	m.list.Clamp()
	var b strings.Builder
	b.WriteString(tui.Title.Render("瀏覽") + " " + tui.Heading.Render(preview.Clean(m.title)) + "\n")
	where := m.root
	if rel, _ := filepath.Rel(m.root, m.dir); rel != "." {
		where += "  " + tui.Key.Render("/"+rel)
	}
	b.WriteString(preview.Clean(where) + "\n")
	info := fmt.Sprintf("%d 項，檔案共 %s", len(m.entries), size(m.dirBytes))
	if p := m.list.PageInfo(); p != "" {
		info += "  ·  " + p
	}
	if m.hidden {
		info += "  ·  顯示隱藏檔"
	}
	b.WriteString(tui.Faint.Render(info) + "\n\n")
	if m.err != nil {
		b.WriteString(tui.Bad.Render("讀不到這個資料夾："+m.err.Error()) + "\n")
	}
	if len(m.entries) == 0 && m.err == nil {
		b.WriteString(tui.Faint.Render("  （空的）") + "\n")
	}
	nameW := max(20, m.w-32)
	start, end := m.list.Visible()
	for i := start; i < end; i++ {
		e := m.entries[i]
		// File names come from the drive: never let one drive the terminal.
		name := preview.Clean(e.name)
		sz := size(e.size)
		if e.dir {
			name += "/"
			sz = ""
		}
		if e.link {
			name += " →"
		}
		mod := ""
		if !e.mod.IsZero() {
			mod = e.mod.Format("2006-01-02 15:04")
		}
		row := tui.Fit(name, nameW) + " " + tui.FitLeft(sz, 7) + "  " + mod
		cursor := "  "
		if i == m.list.Cursor {
			cursor = tui.Key.Render("▸ ")
			row = tui.Selected.Render(row)
		} else if e.dir {
			row = tui.Heading.Render(tui.Fit(name, nameW)) + " " + tui.FitLeft(sz, 7) + "  " + tui.Faint.Render(mod)
		}
		b.WriteString(cursor + row + "\n")
	}
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	for len(lines) < m.h-2 {
		lines = append(lines, "")
	}
	if len(lines) > m.h-2 && m.h > 2 {
		lines = lines[:m.h-2]
	}
	footer := tui.Help("↑↓", "選擇", "PgUp/PgDn", "翻頁", "enter", "開啟／預覽", "←", "上一層", ".", "隱藏檔", "r", "重新整理", "esc", "返回")
	return strings.Join(lines, "\n") + "\n" + m.flash + "\n" + footer
}

func size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	f, u := float64(n), "KMGTPE"
	i := -1
	for f >= 1024 && i < len(u)-1 {
		f /= 1024
		i++
	}
	if f >= 100 {
		return fmt.Sprintf("%.0f%c", f, u[i])
	}
	return fmt.Sprintf("%.1f%c", f, u[i])
}

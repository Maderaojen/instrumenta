// Package previewui shows what internal/preview produces: a pager for
// text (scroll, search, wrap) and a full-screen gallery for images. Any
// tool can open it; it reports back with CloseMsg or GalleryDoneMsg.
package previewui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Maderaojen/instrumenta/internal/preview"
	"github.com/Maderaojen/instrumenta/internal/sys"
	"github.com/Maderaojen/instrumenta/internal/tui"
)

// CloseMsg tells the parent the pager is done.
type CloseMsg struct{}

type loadedMsg struct {
	res preview.Result
	err error
}

type installedMsg struct{ err error }

// Model is the text pager.
type Model struct {
	path string
	dry  bool
	w, h int

	loading bool
	res     preview.Result
	err     error
	spin    spinner.Model
	cancel  context.CancelFunc

	rows     []row // display rows after wrapping
	rowsW    int   // width rows were built for
	top      int
	wrap     bool
	showInfo bool

	searching bool
	search    textinput.Model
	query     string
	matches   []int // line indices
	match     int

	flash string
	btnY  int
}

// row is one screen row: a piece of a source line.
type row struct {
	line  int  // index into Lines
	first bool // first piece of its line (shows the line number)
	plain string
	style string // with colour, or ""
}

// Open starts loading path and returns the pager and the command that
// loads it.
func Open(path string, dryRun bool, w, h int) (*Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	m := &Model{path: path, dry: dryRun, w: w, h: h, loading: true, wrap: true, spin: sp, cancel: cancel}
	load := func() tea.Msg {
		res, err := preview.Open(ctx, path, preview.DefaultLimits)
		return loadedMsg{res, err}
	}
	return m, tea.Batch(load, m.spin.Tick)
}

func (m *Model) Init() tea.Cmd { return nil }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case spinner.TickMsg:
		if !m.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case loadedMsg:
		m.loading = false
		m.res, m.err = msg.res, msg.err
		m.rows, m.rowsW = nil, 0
		m.showInfo = m.res.Kind == preview.KindInfo || m.res.Kind == preview.KindMissing
		return m, nil
	case installedMsg:
		if msg.err != nil {
			m.flash = tui.Bad.Render("安裝沒有完成：" + msg.err.Error())
			return m, nil
		}
		// Load again now that the program is there.
		nm, cmd := Open(m.path, m.dry, m.w, m.h)
		nm.flash = tui.Good.Render("✓ 安裝完成")
		*m = *nm
		return m, cmd
	case tea.MouseMsg:
		if tui.Clicked(msg, m.btnY) {
			return m, m.install()
		}
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			m.scroll(-3)
		case tea.MouseButtonWheelDown:
			m.scroll(3)
		}
		return m, nil
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	if m.searching {
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) close() tea.Cmd {
	if m.cancel != nil {
		m.cancel()
	}
	return func() tea.Msg { return CloseMsg{} }
}

func (m *Model) key(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	m.flash = ""
	if m.searching {
		switch key {
		case "esc":
			m.searching = false
		case "enter":
			m.searching = false
			m.runSearch(m.search.Value())
		default:
			var cmd tea.Cmd
			m.search, cmd = m.search.Update(k)
			return cmd
		}
		return nil
	}
	page := m.bodyRows()
	switch key {
	case "q", "esc", "left", "h", "backspace":
		return m.close()
	case "up", "k":
		m.scroll(-1)
	case "down", "j", "enter":
		m.scroll(1)
	case "pgup", "b", "ctrl+b":
		m.scroll(-page)
	case "pgdown", " ", "f", "ctrl+f":
		m.scroll(page)
	case "ctrl+u":
		m.scroll(-page / 2)
	case "ctrl+d":
		m.scroll(page / 2)
	case "home", "g":
		m.top = 0
	case "end", "G":
		m.top = len(m.rows)
		m.scroll(0)
	case "w":
		m.wrap = !m.wrap
		m.rows, m.rowsW = nil, 0
	case "i":
		if m.res.Kind == preview.KindMissing {
			return m.install()
		}
		m.showInfo = !m.showInfo
	case "/":
		m.searching = true
		m.search = textinput.New()
		m.search.Prompt = "/"
		m.search.SetValue(m.query)
		m.search.CursorEnd()
		m.search.Focus()
		return textinput.Blink
	case "n":
		m.nextMatch(1)
	case "N":
		m.nextMatch(-1)
	}
	return nil
}

func (m *Model) install() tea.Cmd {
	pkgs := preview.Packages(m.res.Deps)
	if len(pkgs) == 0 {
		return nil
	}
	if m.dry {
		m.flash = tui.Warning.Render("[dry-run] sudo apt-get install -y " + strings.Join(pkgs, " "))
		return nil
	}
	if !sys.CanInstall() {
		m.flash = tui.Bad.Render("這台沒有 apt-get，請手動安裝：" + strings.Join(pkgs, " "))
		return nil
	}
	return tea.ExecProcess(sys.InstallCmd(pkgs), func(err error) tea.Msg { return installedMsg{err} })
}

// --- layout ------------------------------------------------------------------

func (m *Model) gutter() int {
	n := len(m.res.Lines)
	w := len(fmt.Sprint(n))
	if w < 3 {
		w = 3
	}
	return w + 1
}

func (m *Model) textWidth() int {
	w := m.w - m.gutter() - 2
	if w < 10 {
		w = 10
	}
	return w
}

// headerRows counts the rows above the text.
func (m *Model) headerRows() int {
	n := 3 // title, format line, blank
	if m.res.Note != "" {
		n++
	}
	if m.showInfo {
		n += len(m.res.Info) + 1
	}
	return n
}

func (m *Model) bodyRows() int {
	n := m.h - m.headerRows() - 2 // footer and flash
	if n < 3 {
		n = 3
	}
	return n
}

// layout splits lines into screen rows for the current width.
func (m *Model) layout() {
	w := m.textWidth()
	if m.rows != nil && m.rowsW == w {
		return
	}
	m.rows, m.rowsW = m.rows[:0], w
	for i, plain := range m.res.Lines {
		styled := ""
		if i < len(m.res.Styled) {
			styled = m.res.Styled[i]
		}
		if !m.wrap || ansi.StringWidth(plain) <= w {
			if !m.wrap {
				plain = ansi.Truncate(plain, w, "…")
				if styled != "" {
					styled = ansi.Truncate(styled, w, "…")
				}
			}
			m.rows = append(m.rows, row{line: i, first: true, plain: plain, style: styled})
			continue
		}
		ps := strings.Split(ansi.Hardwrap(plain, w, true), "\n")
		var ss []string
		if styled != "" {
			ss = strings.Split(ansi.Hardwrap(styled, w, true), "\n")
			if len(ss) != len(ps) {
				ss = nil // the two wrapped differently: drop colour for this line
			}
		}
		for j, p := range ps {
			r := row{line: i, first: j == 0, plain: p}
			if ss != nil {
				r.style = ss[j]
			}
			m.rows = append(m.rows, r)
		}
	}
	m.scroll(0)
}

func (m *Model) scroll(d int) {
	m.top += d
	if max := len(m.rows) - m.bodyRows(); m.top > max {
		m.top = max
	}
	if m.top < 0 {
		m.top = 0
	}
}

// --- search ------------------------------------------------------------------

func (m *Model) runSearch(q string) {
	m.query = q
	m.matches = nil
	if q == "" {
		return
	}
	lq := strings.ToLower(q)
	for i, l := range m.res.Lines {
		if strings.Contains(strings.ToLower(l), lq) {
			m.matches = append(m.matches, i)
		}
	}
	if len(m.matches) == 0 {
		m.flash = tui.Warning.Render("找不到「" + q + "」")
		return
	}
	// The first match at or after the screen's top.
	m.layout()
	cur := 0
	if m.top < len(m.rows) {
		cur = m.rows[m.top].line
	}
	m.match = 0
	for i, l := range m.matches {
		if l >= cur {
			m.match = i
			break
		}
	}
	m.showMatch()
}

func (m *Model) nextMatch(d int) {
	if len(m.matches) == 0 {
		if m.query != "" {
			m.flash = tui.Warning.Render("找不到「" + m.query + "」")
		}
		return
	}
	m.match = (m.match + d + len(m.matches)) % len(m.matches)
	m.showMatch()
}

func (m *Model) showMatch() {
	line := m.matches[m.match]
	for i, r := range m.rows {
		if r.line == line {
			m.top = i - m.bodyRows()/3
			break
		}
	}
	m.scroll(0)
	m.flash = tui.Faint.Render(fmt.Sprintf("第 %d/%d 個符合", m.match+1, len(m.matches)))
}

// highlight marks the query in a plain row.
func highlight(s, q string) string {
	if q == "" {
		return s
	}
	ls, lq := strings.ToLower(s), strings.ToLower(q)
	if len(ls) != len(s) || len(lq) != len(q) {
		return s // lower-casing changed byte lengths: offsets would not line up
	}
	var b strings.Builder
	for {
		i := strings.Index(ls, lq)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(lipgloss.NewStyle().Reverse(true).Render(s[i : i+len(q)]))
		s, ls = s[i+len(q):], ls[i+len(q):]
	}
}

// --- view --------------------------------------------------------------------

func (m *Model) View() string {
	var b strings.Builder
	title := tui.Title.Render("預覽") + " " + tui.Heading.Render(tui.Trunc(preview.Clean(baseName(m.path)), m.w-12))
	b.WriteString(title + "\n")
	if m.loading {
		b.WriteString("\n " + m.spin.View() + " 讀取中…\n")
		return m.finish(b.String(), tui.Help("esc", "返回"))
	}
	if m.err != nil {
		b.WriteString("\n" + tui.Bad.Render("無法預覽："+m.err.Error()) + "\n")
		return m.finish(b.String(), tui.Help("esc", "返回"))
	}
	r := &m.res
	b.WriteString(tui.Faint.Render(r.Format) + "\n")
	if r.Note != "" {
		b.WriteString(tui.Warning.Render(r.Note) + "\n")
	}
	if m.showInfo {
		b.WriteString(infoBlock(r.Info) + "\n")
	}
	b.WriteString("\n")

	if r.Kind == preview.KindMissing {
		pkgs := preview.Packages(r.Deps)
		var progs []string
		for _, d := range r.Deps {
			progs = append(progs, d.Program)
		}
		b.WriteString(tui.Warning.Render("預覽"+r.Format+"需要 "+strings.Join(progs, "、")+"，這台還沒裝。") + "\n\n")
		b.WriteString(tui.InstallButton(pkgs) + "  " + tui.Faint.Render("按 i 或用滑鼠點") + "\n")
		return m.finish(b.String(), tui.Help("i", "安裝", "esc", "返回"))
	}
	if r.Kind == preview.KindInfo || r.Kind == preview.KindImage {
		return m.finish(b.String(), tui.Help("esc", "返回"))
	}

	m.layout()
	body := m.bodyRows()
	if len(m.rows) == 0 {
		b.WriteString(tui.Faint.Render("（空的）") + "\n")
	}
	gw := m.gutter()
	cur := -1
	if len(m.matches) > 0 {
		cur = m.matches[m.match]
	}
	for i := m.top; i < m.top+body && i < len(m.rows); i++ {
		rw := m.rows[i]
		num := strings.Repeat(" ", gw)
		if rw.first {
			num = fmt.Sprintf("%*d ", gw-1, rw.line+1)
		}
		g := tui.Faint.Render(num)
		if rw.line == cur {
			g = tui.Key.Render(num)
		}
		text := rw.style
		if text == "" || (m.query != "" && rw.line == cur) {
			text = highlight(rw.plain, m.query)
		}
		b.WriteString(g + " " + text + "\x1b[0m\n")
	}
	pos := ""
	if len(m.rows) > body {
		end := min(m.top+body, len(m.rows))
		pct := 100 * end / len(m.rows)
		pos = fmt.Sprintf("%d%%", pct)
	}
	help := tui.Help("↑↓", "捲動", "空白/b", "翻頁", "/", "搜尋", "n/N", "下一個", "w", "換行", "i", "資訊", "esc", "返回")
	if m.searching {
		help = m.search.View() + "  " + tui.Faint.Render("enter 搜尋 · esc 取消")
	}
	return m.finish(b.String(), help+"  "+tui.Faint.Render(pos))
}

// finish pins the flash and footer to the bottom of the screen and
// records where the install button landed.
func (m *Model) finish(body, footer string) string {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	max := m.h - 2
	if max < 1 {
		max = 1
	}
	if len(lines) > max {
		lines = lines[:max]
	}
	for len(lines) < max {
		lines = append(lines, "")
	}
	out := strings.Join(lines, "\n") + "\n" + m.flash + "\n" + footer
	m.btnY = tui.ButtonRow(out)
	return out
}

func infoBlock(info []string) string {
	var lines []string
	for _, kv := range info {
		k, v, _ := strings.Cut(kv, "\t")
		lines = append(lines, "  "+tui.Faint.Render(tui.Fit(k, 10))+" "+v)
	}
	return strings.Join(lines, "\n")
}

func baseName(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// Text shows text that is not in a file, e.g. a file about to be written,
// in the same pager. name picks the syntax colouring and the title.
func Text(name, format, text string, w, h int) *Model {
	lines := preview.SplitLines(text) // also removes control characters
	return &Model{path: name, w: w, h: h, wrap: true, res: preview.Result{
		Kind: preview.KindText, Format: format, Lines: lines, Styled: preview.Highlight(name, lines),
	}}
}

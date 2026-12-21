// Package tui holds what every instrumenta tool's screen shares: colours,
// layout helpers that measure Chinese text correctly, a paged list cursor
// and a progress bar.
package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

// Colours, chosen to stay readable on dark and light terminals.
var (
	Accent  = lipgloss.AdaptiveColor{Light: "#005FD7", Dark: "#5FAFFF"}
	OK      = lipgloss.AdaptiveColor{Light: "#008700", Dark: "#5FD75F"}
	Warn    = lipgloss.AdaptiveColor{Light: "#AF5F00", Dark: "#FFAF00"}
	Danger  = lipgloss.AdaptiveColor{Light: "#D70000", Dark: "#FF5F5F"}
	Dim     = lipgloss.AdaptiveColor{Light: "#6C6C6C", Dark: "#8A8A8A"}
	BarBack = lipgloss.AdaptiveColor{Light: "#D0D0D0", Dark: "#3A3A3A"}
)

// Styles.
var (
	Title     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(Accent).Padding(0, 1)
	Heading   = lipgloss.NewStyle().Bold(true).Foreground(Accent)
	Selected  = lipgloss.NewStyle().Bold(true).Reverse(true)
	Faint     = lipgloss.NewStyle().Foreground(Dim)
	Good      = lipgloss.NewStyle().Foreground(OK)
	Warning   = lipgloss.NewStyle().Foreground(Warn).Bold(true)
	Bad       = lipgloss.NewStyle().Foreground(Danger).Bold(true)
	Key       = lipgloss.NewStyle().Bold(true).Foreground(Accent)
	Button    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(Accent)
	Box       = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(Dim).Padding(0, 1)
	DangerBox = lipgloss.NewStyle().Border(lipgloss.ThickBorder()).BorderForeground(Danger).Padding(0, 1)
)

// Ambiguous-width characters (█, …, box lines) count as one cell, as Lip
// Gloss counts them, even under a zh_TW locale; otherwise columns drift.
func init() {
	runewidth.DefaultCondition.EastAsianWidth = false
}

// Width is the display width of s in terminal cells (CJK counts as 2).
func Width(s string) int { return runewidth.StringWidth(s) }

// Fit truncates or pads s to exactly w cells.
func Fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if Width(s) > w {
		s = runewidth.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-Width(s))
}

// Trunc shortens s to at most w cells.
func Trunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return runewidth.Truncate(s, w, "…")
}

// FitLeft right-aligns s in w cells.
func FitLeft(s string, w int) string {
	if Width(s) > w {
		s = runewidth.Truncate(s, w, "…")
	}
	return strings.Repeat(" ", w-Width(s)) + s
}

// Bar draws a w-cell bar filled to frac (0..1).
func Bar(frac float64, w int, fill lipgloss.TerminalColor) string {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n := int(frac*float64(w) + 0.5)
	return lipgloss.NewStyle().Foreground(fill).Render(strings.Repeat("█", n)) +
		lipgloss.NewStyle().Foreground(BarBack).Render(strings.Repeat("█", w-n))
}

// UsageColour is green, then amber past 80%, red past 95%.
func UsageColour(frac float64) lipgloss.TerminalColor {
	switch {
	case frac >= 0.95:
		return Danger
	case frac >= 0.8:
		return Warn
	}
	return OK
}

// Help renders key hints: pairs of key and meaning.
func Help(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, Key.Render(pairs[i])+" "+Faint.Render(pairs[i+1]))
	}
	return strings.Join(parts, Faint.Render("  ·  "))
}

// List is a cursor over n rows shown a page at a time.
type List struct {
	Cursor, Offset, N, Height int
}

// Clamp keeps the cursor in range and on the visible page.
func (l *List) Clamp() {
	if l.Height < 1 {
		l.Height = 1
	}
	if l.Cursor >= l.N {
		l.Cursor = l.N - 1
	}
	if l.Cursor < 0 {
		l.Cursor = 0
	}
	if l.Cursor < l.Offset {
		l.Offset = l.Cursor
	}
	if l.Cursor >= l.Offset+l.Height {
		l.Offset = l.Cursor - l.Height + 1
	}
	if max := l.N - l.Height; l.Offset > max {
		l.Offset = max
	}
	if l.Offset < 0 {
		l.Offset = 0
	}
}

// Move handles the usual navigation keys and reports whether it used key.
func (l *List) Move(key string) bool {
	switch key {
	case "up", "k":
		l.Cursor--
	case "down", "j":
		l.Cursor++
	case "pgup", "ctrl+b", "b":
		l.Cursor -= l.Height
	case "pgdown", "ctrl+f", "f", " ":
		l.Cursor += l.Height
	case "home", "g":
		l.Cursor = 0
	case "end", "G":
		l.Cursor = l.N - 1
	default:
		return false
	}
	l.Clamp()
	return true
}

// Visible returns the [start, end) rows of the current page.
func (l List) Visible() (int, int) {
	end := l.Offset + l.Height
	if end > l.N {
		end = l.N
	}
	return l.Offset, end
}

// PageInfo is "第 2/5 頁 · 共 87 項", or "" when everything fits.
func (l List) PageInfo() string {
	if l.N <= l.Height || l.Height < 1 {
		return ""
	}
	pages := (l.N + l.Height - 1) / l.Height
	page := l.Offset/l.Height + 1
	if l.Offset+l.Height >= l.N {
		page = pages
	}
	return fmt.Sprintf("第 %d/%d 頁 · 共 %d 項", page, pages, l.N)
}

// buttonMark finds the install button's row after the screen is drawn.
const buttonMark = "［ 安裝 "

// InstallButton is the clickable button that installs packages.
func InstallButton(pkgs []string) string {
	return Button.Render(buttonMark + strings.Join(pkgs, " ") + " ］")
}

// ButtonRow is the screen row of the install button in a drawn screen, or
// 0 when there is none (row 0 is always the title).
func ButtonRow(screen string) int {
	row := 0
	for i, l := range strings.Split(screen, "\n") {
		if strings.Contains(l, buttonMark) {
			row = i
		}
	}
	return row
}

// Clicked reports a left click on the given screen row.
func Clicked(msg tea.MouseMsg, row int) bool {
	return row > 0 && msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && msg.Y == row
}

// Package tui holds what instrumenta's tools share as parts of one program:
// the main menu's entries, and how a tool hands the screen back. Colours,
// lists and the file viewers come from specula.
package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Maderaojen/specula/view"
)

// App is the program's name in the prompts specula shows.
const App = "instrumenta"

// Viewing are the options for specula's viewers.
func Viewing(dryRun bool) view.Options { return view.Options{App: App, DryRun: dryRun} }

// BackMsg asks the program to leave the current tool: back to the main
// menu, or out of the program when the tool was started directly.
type BackMsg struct{}

// Back is a command that sends BackMsg.
func Back() tea.Msg { return BackMsg{} }

// Tool is one entry of the main menu.
type Tool struct {
	ID   string // subcommand, e.g. "usb"
	Name string
	Desc string
	New  func(dryRun bool) tea.Model
}

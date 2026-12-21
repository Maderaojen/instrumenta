package tui

import tea "github.com/charmbracelet/bubbletea"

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

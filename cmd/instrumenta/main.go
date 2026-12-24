// Command instrumenta is a set of interactive host tools.
//
//	instrumenta              main menu
//	instrumenta usb          USB drives: view, mount, back up, check, wipe
//	instrumenta doctor       which system programs the tools need are missing
//	instrumenta --dry-run …  show privileged commands instead of running them
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Maderaojen/instrumenta/internal/tui"
	"github.com/Maderaojen/instrumenta/internal/usbui"
	"github.com/Maderaojen/specula/browse"
	"github.com/Maderaojen/specula/deps"
	"github.com/Maderaojen/specula/locale"
	"github.com/Maderaojen/specula/ui"
)

// version is set at build time: -ldflags "-X main.version=…".
var version = "dev"

var tools = []tui.Tool{
	{ID: "usb", Name: "USB 隨身碟", Desc: "查看、掛載、備份、健康檢查、真實容量測試、清除格式化、製作開機碟", New: usbui.New},
	{ID: "view", Name: "檔案預覽", Desc: "瀏覽資料夾，預覽文字、圖片、Office、PDF、壓縮檔", New: func(dry bool) tea.Model { return newViewer(startDir, "", dry) }},
}

// startDir is where the program was started, before it moves to the home
// directory; `instrumenta view` starts there.
var startDir = "."

// programs are the system programs the tools call, with their Ubuntu package.
var programs = []struct{ prog, pkg, why string }{
	{"lsblk", "util-linux", "偵測磁碟"},
	{"sudo", "sudo", "取得管理員權限"},
	{"mount", "mount", "掛載"},
	{"wipefs", "util-linux", "清除"},
	{"sfdisk", "fdisk", "建立分割表"},
	{"dd", "coreutils", "讀取測試、寫零、寫入映像"},
	{"udevadm", "udev", "等待新分割區"},
	{"udisksctl", "udisks2", "安全退出（切斷電源）"},
	{"mkfs.exfat", "exfatprogs", "格式化 exFAT"},
	{"mkfs.vfat", "dosfstools", "格式化 FAT32"},
	{"mkfs.ntfs", "ntfs-3g", "格式化 NTFS"},
	{"mkfs.ext4", "e2fsprogs", "格式化 ext4"},
	{"journalctl", "systemd", "讀取錯誤紀錄"},
	{"f3probe", "f3", "檢查真實容量（抓假容量碟）"},
	{"rsync", "rsync", "製作 Windows 安裝碟：複製檔案"},
	{"wimlib-imagex", "wimtools", "製作 Windows 安裝碟：切割超過 4 GB 的 install.wim"},
}

func main() {
	locale.Use(locale.TraditionalChinese)
	// Started from inside a mounted drive, the program would itself keep the
	// drive busy and make unmounting fail. Work from the home directory.
	if wd, err := os.Getwd(); err == nil {
		startDir = wd
	}
	if home, err := os.UserHomeDir(); err == nil {
		_ = os.Chdir(home)
	}
	dry := flag.Bool("dry-run", false, "只顯示需要管理員權限的指令，不執行")
	showVersion := flag.Bool("version", false, "顯示版本")
	flag.Usage = usage
	flag.Parse()
	if *showVersion {
		fmt.Println("instrumenta", version)
		return
	}
	args := flag.Args()
	if len(args) > 0 {
		switch args[0] {
		case "doctor":
			os.Exit(doctor(len(args) > 1 && args[1] == "--quiet"))
		case "help", "-h", "--help":
			usage()
			return
		case "view":
			target := startDir
			if len(args) > 1 {
				target = args[1]
				if !filepath.IsAbs(target) {
					target = filepath.Join(startDir, target)
				}
			}
			fi, err := os.Stat(target)
			if err != nil {
				fmt.Fprintln(os.Stderr, "instrumenta：", err)
				os.Exit(1)
			}
			if fi.IsDir() {
				run(direct{newViewer(target, "", *dry)})
			} else {
				run(direct{newViewer(filepath.Dir(target), filepath.Base(target), *dry)})
			}
			return
		}
		for _, t := range tools {
			if t.ID == args[0] {
				run(direct{t.New(*dry)})
				return
			}
		}
		fmt.Fprintf(os.Stderr, "instrumenta：不認得「%s」\n\n", args[0])
		usage()
		os.Exit(2)
	}
	run(newMenu(*dry))
}

func usage() {
	fmt.Fprintf(os.Stderr, "instrumenta %s：互動式主機工具\n\n用法：\n  instrumenta [--dry-run] [工具]\n\n工具：\n", version)
	for _, t := range tools {
		fmt.Fprintf(os.Stderr, "  %-8s %s：%s\n", t.ID, t.Name, t.Desc)
	}
	fmt.Fprintf(os.Stderr, "\n  instrumenta view [資料夾或檔案]   直接瀏覽或預覽\n")
	fmt.Fprintf(os.Stderr, "  %-8s 檢查需要的系統程式是否都裝了\n\n選項：\n  --dry-run  需要管理員權限的操作只顯示指令，不執行\n  --version  顯示版本\n", "doctor")
}

func run(m tea.Model) {
	// Mouse: the install button can be clicked. Hold Shift to select text.
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "instrumenta：", err)
		os.Exit(1)
	}
}

// doctor prints which programs are missing and the apt command that
// installs them. It returns 1 when something is missing.
func doctor(quiet bool) int {
	pkgs := map[string]bool{}
	for _, d := range programs {
		ok := deps.Have(d.prog)
		if !ok {
			pkgs[d.pkg] = true
		}
		if quiet && ok {
			continue
		}
		mark := "✓"
		if !ok {
			mark = "✗"
		}
		fmt.Printf("  %s %-11s %-11s %s\n", mark, d.prog, d.pkg, d.why)
	}
	if len(pkgs) == 0 {
		if !quiet {
			fmt.Println("\n都裝好了。")
		}
		return 0
	}
	var list []string
	for p := range pkgs {
		list = append(list, p)
	}
	sort.Strings(list)
	fmt.Printf("\n缺少的套件可以這樣安裝：\n  sudo apt-get install -y %s\n", strings.Join(list, " "))
	return 1
}

// viewer is the file-preview tool: the browser, turned into a tool that
// leaves with tui.BackMsg.
type viewer struct {
	bw   *browse.Model
	open string // a file to open at once
}

func newViewer(dir, file string, dry bool) tea.Model {
	bw := browse.New(dir, dir, tui.Viewing(dry), 80, 24)
	if file != "" {
		bw.Select(file)
	}
	return &viewer{bw: bw, open: file}
}

func (v *viewer) Init() tea.Cmd {
	if v.open != "" {
		// Wait for the real window size before opening the file.
		return func() tea.Msg { return openNow{} }
	}
	return nil
}

type openNow struct{}

func (v *viewer) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case browse.CloseMsg:
		return v, tui.Back
	case openNow:
		return v, v.bw.OpenSelected()
	}
	_, cmd := v.bw.Update(msg)
	return v, cmd
}

func (v *viewer) View() string { return v.bw.View() }

// direct runs one tool without the menu: leaving the tool ends the program.
type direct struct{ tea.Model }

func (d direct) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(tui.BackMsg); ok {
		return d, tea.Quit
	}
	m, cmd := d.Model.Update(msg)
	return direct{m}, cmd
}

// --- main menu -----------------------------------------------------------------

type menu struct {
	dry   bool
	list  ui.List
	child tea.Model
	w, h  int
}

func newMenu(dry bool) *menu {
	return &menu{dry: dry, list: ui.List{N: len(tools), Height: len(tools)}}
}

func (m *menu) Init() tea.Cmd {
	// With a single tool there is nothing to choose: open it.
	if len(tools) == 1 {
		return m.open(0)
	}
	return nil
}

func (m *menu) open(i int) tea.Cmd {
	m.child = tools[i].New(m.dry)
	cmds := []tea.Cmd{m.child.Init()}
	if m.w > 0 {
		w, h := m.w, m.h
		cmds = append(cmds, func() tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} })
	}
	return tea.Batch(cmds...)
}

func (m *menu) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.w, m.h = ws.Width, ws.Height
	}
	if _, ok := msg.(tui.BackMsg); ok {
		if len(tools) == 1 {
			return m, tea.Quit
		}
		m.child = nil
		return m, nil
	}
	if m.child != nil {
		var cmd tea.Cmd
		m.child, cmd = m.child.Update(msg)
		return m, cmd
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "enter", "right", "l":
			return m, m.open(m.list.Cursor)
		default:
			m.list.Move(k.String())
		}
	}
	return m, nil
}

func (m *menu) View() string {
	if m.child != nil {
		return m.child.View()
	}
	var b strings.Builder
	b.WriteString(ui.Title.Render("instrumenta "+version) + "\n\n")
	for i, t := range tools {
		cursor := "  "
		name := ui.Fit(t.Name, 14)
		if i == m.list.Cursor {
			cursor = ui.Key.Render("▸ ")
			name = ui.Selected.Render(name)
		}
		b.WriteString(cursor + name + " " + ui.Faint.Render(t.Desc) + "\n")
	}
	b.WriteString("\n" + ui.Help("↑↓", "選擇", "enter", "開啟", "q", "離開"))
	return b.String()
}

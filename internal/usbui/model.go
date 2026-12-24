// Package usbui is the interactive screen of the USB tool.
package usbui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Maderaojen/instrumenta/internal/sys"
	"github.com/Maderaojen/instrumenta/internal/tui"
	"github.com/Maderaojen/instrumenta/internal/usb"
	"github.com/Maderaojen/instrumenta/internal/winiso"
	"github.com/Maderaojen/specula/browse"
	"github.com/Maderaojen/specula/deps"
	"github.com/Maderaojen/specula/preview"
	"github.com/Maderaojen/specula/ui"
	"github.com/Maderaojen/specula/view"
)

type screen int

const (
	scrList screen = iota
	scrActions
	scrPick
	scrBrowse
	scrFormat
	scrInput
	scrConfirm
	scrRun
)

type action int

const (
	actNone action = iota
	actMount
	actUnmount
	actBrowse
	actBackup
	actHealth
	actFormat
	actRename
	actImage
	actEject
	actProbe
	actCapacity
	actWindows // not in the menu: "i" with a Windows ISO
)

type actionItem struct {
	act      action
	key      string
	name     string
	desc     string
	disabled string // why it cannot be used now; "" when it can
	danger   bool
}

// Model is the USB tool's screen.
type Model struct {
	dry  bool
	user usb.User
	home string
	w, h int

	disks    []usb.Disk
	scanErr  error
	scanned  time.Time
	list     ui.List
	selName  string
	scr      screen
	flash    string
	flashBad bool

	acts    []actionItem
	actList ui.List
	pending action

	parts    []usb.Partition
	partList ui.List
	part     usb.Partition

	bw    *browse.Model // the file browser, while scr == scrBrowse
	pager *view.Model   // a text pager over the current screen, e.g. autounattend.xml

	fsIdx   int
	zero    bool
	field   int
	label   textinput.Model
	formErr string

	input     textinput.Model
	inputErr  string
	isoList   []string
	isoCursor int

	conf confirm
	run  runState
	spin spinner.Model

	btnY int // screen row of the install button in the last view; 0 = none
}

// confirm is the screen that shows a plan before it runs.
type confirm struct {
	title   string
	body    []string
	steps   []sys.Step
	danger  bool // the user types the device name to go on
	typed   textinput.Model
	err     string
	missing map[string]string
	after   action // what to do once the plan has run
	target  string // the mount point, for after
	backup  *backupJob
	win     *winJob // a Windows installer: tab toggles autounattend.xml
}

// winJob is what a Windows installer confirmation is built from.
type winJob struct {
	disk     usb.Disk
	iso      string
	info     winiso.Info
	unattend bool
	work     string
}

type backupJob struct {
	part     usb.Partition
	when     time.Time
	src, dst string
	bytes    int64
	files    int64
}

// New makes the screen; dryRun shows privileged commands instead of running them.
func New(dryRun bool) tea.Model {
	home, _ := os.UserHomeDir()
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = ui.Heading
	return &Model{dry: dryRun, user: usb.CurrentUser(), home: home, spin: sp, w: 100, h: 30}
}

// --- messages ----------------------------------------------------------------

type scanMsg struct {
	disks []usb.Disk
	err   error
}
type tickMsg struct{}
type sudoMsg struct{ err error }
type installMsg struct {
	err  error
	then installThen
}

// installThen says where to go once packages are installed.
type installThen int

const (
	thenStay   installThen = iota // back to the screen, re-checked
	thenFormat                    // the format form: go on to the confirmation
)

type evtMsg struct{ ev sys.Event }
type backupProgMsg struct{ p usb.BackupProgress }
type backupDoneMsg struct {
	r   usb.BackupResult
	err error
}
type measureMsg struct {
	job *backupJob
	err error
}

func scan() tea.Msg {
	d, err := usb.Scan()
	return scanMsg{d, err}
}

// ioTickMsg samples a running step's disk I/O.
type ioTickMsg struct{}

func ioTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return ioTickMsg{} })
}

func tick() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) Init() tea.Cmd { return tea.Batch(scan, tick(), m.spin.Tick) }

// --- helpers -----------------------------------------------------------------

func (m *Model) selected() (usb.Disk, bool) {
	for _, d := range m.disks {
		if d.Name == m.selName {
			return d, true
		}
	}
	return usb.Disk{}, false
}

func (m *Model) setFlash(s string, bad bool) { m.flash, m.flashBad = s, bad }

func (m *Model) bodyHeight() int {
	h := m.h - 4 // title, blank, footer, flash
	if h < 3 {
		h = 3
	}
	return h
}

// mounted reads the mount points in use, to avoid mounting over one.
func mounted() map[string]bool {
	out := map[string]bool{}
	f, err := os.Open("/proc/self/mounts")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) > 1 {
			out[unescapeMount(fields[1])] = true
		}
	}
	return out
}

func unescapeMount(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

// --- update ------------------------------------------------------------------

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// A pager owns the screen until closed.
	if m.pager != nil {
		switch msg := msg.(type) {
		case tickMsg, scanMsg, spinner.TickMsg:
		case view.CloseMsg:
			m.pager = nil
			return m, nil
		default:
			if ws, ok := msg.(tea.WindowSizeMsg); ok {
				m.w, m.h = ws.Width, ws.Height
			}
			_, cmd := m.pager.Update(msg)
			return m, cmd
		}
	}
	// The browser owns the screen; drive scanning still runs underneath.
	if m.scr == scrBrowse && m.bw != nil {
		switch msg := msg.(type) {
		case tickMsg, scanMsg:
		case browse.CloseMsg:
			m.scr, m.bw = scrList, nil
			return m, scan
		default:
			if ws, ok := msg.(tea.WindowSizeMsg); ok {
				m.w, m.h = ws.Width, ws.Height
			}
			_, cmd := m.bw.Update(msg)
			return m, cmd
		}
	}
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case ioTickMsg:
		r := &m.run
		if m.scr != scrRun || r.finished || r.cur >= len(r.steps) || r.steps[r.cur].Watch == "" {
			return m, nil
		}
		if r.status[r.cur] == stRunning {
			r.io.sample(r.steps[r.cur].Watch)
		}
		return m, ioTick()
	case tickMsg:
		if m.scr == scrRun && !m.run.finished {
			return m, tick()
		}
		return m, tea.Batch(scan, tick())

	case scanMsg:
		m.scanErr = msg.err
		if msg.err == nil {
			m.disks = msg.disks
			m.scanned = time.Now()
		}
		m.list.N = len(m.disks)
		idx := -1
		for i, d := range m.disks {
			if d.Name == m.selName {
				idx = i
			}
		}
		if idx < 0 && len(m.disks) > 0 {
			idx = m.list.Cursor
			if idx >= len(m.disks) {
				idx = len(m.disks) - 1
			}
			if idx < 0 {
				idx = 0
			}
			if m.scr != scrList && m.scr != scrRun {
				m.scr = scrList
				m.setFlash("選取的隨身碟已經不在了", true)
			}
		}
		if idx >= 0 {
			m.list.Cursor = idx
			m.selName = m.disks[idx].Name
		} else {
			m.selName = ""
			if m.scr != scrList && m.scr != scrRun {
				m.scr = scrList
			}
		}
		if m.scr == scrActions {
			if d, ok := m.selected(); ok {
				m.acts = actionsFor(d)
				m.actList.N = len(m.acts)
				m.actList.Clamp()
			}
		}
		return m, nil

	case sudoMsg:
		if msg.err != nil {
			m.scr = scrConfirm
			m.conf.err = "沒有取得管理員權限（密碼錯誤或已取消）"
			return m, nil
		}
		return m, m.startRun()

	case installMsg:
		if msg.err != nil {
			m.setFlash("安裝沒有完成："+msg.err.Error(), true)
		} else {
			m.setFlash("✓ 安裝完成", false)
		}
		if m.scr == scrConfirm {
			m.conf.missing = usb.Required(m.conf.steps)
			if len(m.conf.missing) == 0 {
				m.conf.err = ""
			}
		}
		if msg.err == nil && msg.then == thenFormat && m.scr == scrFormat && len(m.formMissing()) == 0 {
			return m, m.submitFormat()
		}
		return m, nil

	case tea.MouseMsg:
		// The install button is the only thing that takes clicks.
		if ui.Clicked(msg, m.btnY) {
			return m, m.pressInstall()
		}
		return m, nil

	case evtMsg:
		return m, m.onEvent(msg.ev)

	case measureMsg:
		if m.scr != scrRun {
			return m, nil
		}
		if msg.err != nil {
			m.run.finish(msg.err)
			return m, nil
		}
		return m, m.startBackup(msg.job)

	case backupProgMsg:
		m.run.bytes = msg.p.Bytes
		m.run.current = msg.p.Current
		m.run.files = msg.p.Files
		return m, m.waitRun()

	case backupDoneMsg:
		m.run.backupResult = &msg.r
		m.run.bytes = msg.r.Bytes
		m.run.files = msg.r.Files
		m.run.finish(msg.err)
		return m, scan

	case tea.KeyMsg:
		return m, m.onKey(msg)
	}

	// Text inputs need the remaining messages (cursor blink).
	var cmd tea.Cmd
	switch m.scr {
	case scrFormat:
		m.label, cmd = m.label.Update(msg)
	case scrInput:
		m.input, cmd = m.input.Update(msg)
	case scrConfirm:
		m.conf.typed, cmd = m.conf.typed.Update(msg)
	}
	return m, cmd
}

func (m *Model) onKey(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" {
		if m.scr == scrRun && !m.run.finished {
			m.run.cancelNow()
			return nil
		}
		return tea.Quit
	}
	m.flash = ""
	switch m.scr {
	case scrList:
		return m.keyList(key)
	case scrActions:
		return m.keyActions(key)
	case scrPick:
		return m.keyPick(key)
	case scrFormat:
		return m.keyFormat(k)
	case scrInput:
		return m.keyInput(k)
	case scrConfirm:
		return m.keyConfirm(k)
	case scrRun:
		return m.keyRun(key)
	}
	return nil
}

func (m *Model) keyList(key string) tea.Cmd {
	m.list.N = len(m.disks)
	m.list.Height = len(m.disks) + 1
	switch key {
	case "q", "esc":
		return tui.Back
	case "up", "k", "down", "j", "home", "end":
		m.list.Move(key)
		if len(m.disks) > 0 {
			m.selName = m.disks[m.list.Cursor].Name
		}
		return nil
	case "r":
		m.setFlash("已重新整理（另外每 3 秒會自動更新）", false)
		return scan
	}
	d, ok := m.selected()
	if !ok {
		return nil
	}
	if key == "enter" || key == "right" || key == "l" {
		m.acts = actionsFor(d)
		m.actList = ui.List{N: len(m.acts)}
		m.scr = scrActions
		return nil
	}
	for _, a := range actionsFor(d) {
		if a.key == key {
			return m.choose(d, a)
		}
	}
	return nil
}

func (m *Model) keyActions(key string) tea.Cmd {
	d, ok := m.selected()
	if !ok {
		m.scr = scrList
		return nil
	}
	m.actList.Height = len(m.acts)
	switch key {
	case "esc", "q", "left", "h", "backspace":
		m.scr = scrList
		return nil
	case "enter", "right", "l":
		return m.choose(d, m.acts[m.actList.Cursor])
	}
	if m.actList.Move(key) {
		return nil
	}
	for i, a := range m.acts {
		if a.key == key {
			m.actList.Cursor = i
			return m.choose(d, a)
		}
	}
	return nil
}

// choose starts an action on a disk.
func (m *Model) choose(d usb.Disk, a actionItem) tea.Cmd {
	if a.disabled != "" {
		m.setFlash(a.name+"："+a.disabled, true)
		return nil
	}
	m.pending = a.act
	switch a.act {
	case actMount, actBrowse, actBackup, actRename:
		var parts []usb.Partition
		for _, p := range d.Mountable() {
			switch a.act {
			case actMount:
				if p.Mounted() {
					continue
				}
			case actRename:
				if prog, _ := usb.LabelTool(p.FSType); prog == "" {
					continue
				}
			}
			parts = append(parts, p)
		}
		if len(parts) == 1 {
			return m.withPart(d, parts[0])
		}
		m.parts = parts
		m.partList = ui.List{N: len(parts)}
		// Start on the first mounted one, or the largest, for browsing.
		best := 0
		for i, p := range parts {
			if p.Mounted() && !parts[best].Mounted() || (p.Mounted() == parts[best].Mounted() && p.Size > parts[best].Size) {
				best = i
			}
		}
		m.partList.Cursor = best
		m.scr = scrPick
		return nil
	case actUnmount:
		return m.confirmPlan(confirm{title: "卸載 " + d.Path, steps: usb.UnmountPlan(d), body: diskSummary(d)})
	case actEject:
		return m.confirmPlan(confirm{title: "安全退出 " + d.Path, steps: usb.EjectPlan(d), body: append(diskSummary(d), "", "卸載所有分割區並切斷電源，完成後就可以直接拔掉。")})
	case actHealth:
		return m.healthConfirm(d)
	case actCapacity:
		return m.capacityConfirm(d)
	case actProbe:
		// Harmless and asked for directly: no confirmation step.
		m.conf = confirm{title: "重新偵測 " + d.Path, steps: usb.ProbePlan(d)}
		return m.proceed()
	case actFormat:
		m.openFormat(d)
		return textinput.Blink
	case actImage:
		m.openImageInput()
		return textinput.Blink
	}
	return nil
}

func (m *Model) keyPick(key string) tea.Cmd {
	m.partList.Height = len(m.parts)
	switch key {
	case "esc", "q", "left", "h", "backspace":
		m.scr = scrActions
		if d, ok := m.selected(); ok {
			m.acts = actionsFor(d)
		}
		return nil
	case "enter", "right", "l":
		d, ok := m.selected()
		if !ok || len(m.parts) == 0 {
			m.scr = scrList
			return nil
		}
		return m.withPart(d, m.parts[m.partList.Cursor])
	}
	m.partList.Move(key)
	return nil
}

// withPart continues an action once its partition is known.
func (m *Model) withPart(d usb.Disk, p usb.Partition) tea.Cmd {
	m.part = p
	switch m.pending {
	case actMount:
		return m.mountThen(d, p, actNone)
	case actBrowse:
		if p.Mounted() {
			return m.openBrowser(p.MountPoint(), p)
		}
		return m.mountThen(d, p, actBrowse)
	case actBackup:
		if p.Mounted() {
			return m.backupConfirm(p, p.MountPoint())
		}
		return m.mountThen(d, p, actBackup)
	case actRename:
		m.input = textinput.New()
		m.input.SetValue(p.Label)
		m.input.CharLimit = 32
		m.input.Width = 32
		m.input.Focus()
		m.inputErr = ""
		m.isoList = nil
		m.scr = scrInput
		return textinput.Blink
	}
	return nil
}

func (m *Model) mountThen(d usb.Disk, p usb.Partition, after action) tea.Cmd {
	used := mounted()
	target := usb.MountTarget(p, m.user, func(t string) bool { return used[t] })
	c := confirm{
		title:  "掛載 " + p.Path,
		steps:  usb.MountPlan(p, target, m.user),
		after:  after,
		target: target,
		body: []string{
			partLine(p),
			"",
			"掛載到 " + ui.Heading.Render(target),
		},
	}
	if o := usb.MountOptions(p.FSType, m.user); strings.Contains(o, "uid=") {
		c.body = append(c.body, ui.Faint.Render("檔案會屬於 "+m.user.Name+"，中文檔名用 UTF-8 顯示"))
	}
	if p.FSType == "iso9660" {
		c.body = append(c.body, ui.Faint.Render("ISO 映像只能讀，不能寫入"))
	}
	// Mounting is harmless: skip the confirmation step.
	m.conf = c
	return m.proceed()
}

// --- format ------------------------------------------------------------------

func (m *Model) openFormat(d usb.Disk) {
	m.fsIdx, m.zero, m.field, m.formErr = 0, false, 0, ""
	m.label = textinput.New()
	m.label.CharLimit = 32
	m.label.Width = 24
	name := ""
	for _, p := range d.Parts {
		if p.Label != "" && !strings.Contains(strings.ToLower(p.Label), "ubuntu") && p.Label != "writable" && p.Label != "ESP" {
			name = p.Label
			break
		}
	}
	if name == "" {
		name = "USB"
	}
	m.label.SetValue(name)
	m.scr = scrFormat
}

func (m *Model) keyFormat(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	switch key {
	case "esc":
		m.scr = scrActions
		return nil
	case "tab", "down":
		m.field = (m.field + 1) % 3
	case "shift+tab", "up":
		m.field = (m.field + 2) % 3
	case "enter":
		if pkgs := m.formMissing(); len(pkgs) > 0 && !m.dry {
			// Install first, then carry on to the confirmation by itself.
			return m.installPkgs(pkgs, thenFormat)
		}
		return m.submitFormat()
	case "i":
		if m.field != 1 {
			if pkgs := m.formMissing(); len(pkgs) > 0 {
				return m.installPkgs(pkgs, thenStay)
			}
		}
	}
	switch m.field {
	case 0:
		switch key {
		case "left", "h":
			m.fsIdx = (m.fsIdx + len(usb.Filesystems) - 1) % len(usb.Filesystems)
		case "right", "l", " ":
			m.fsIdx = (m.fsIdx + 1) % len(usb.Filesystems)
		}
	case 1:
		m.label.Focus()
		var cmd tea.Cmd
		m.label, cmd = m.label.Update(k)
		m.formErr = ""
		return cmd
	case 2:
		if key == " " || key == "left" || key == "right" || key == "x" {
			m.zero = !m.zero
		}
	}
	if m.field == 1 {
		m.label.Focus()
	} else {
		m.label.Blur()
	}
	return nil
}

// formMissing lists the packages the chosen format needs and lacks.
func (m *Model) formMissing() []string {
	fs := usb.Filesystems[m.fsIdx]
	if deps.Have(fs.Mkfs) {
		return nil
	}
	return []string{fs.Package}
}

// submitFormat checks the form and shows the confirmation.
func (m *Model) submitFormat() tea.Cmd {
	{
		d, ok := m.selected()
		if !ok {
			m.scr = scrList
			return nil
		}
		fs := usb.Filesystems[m.fsIdx]
		opts := usb.FormatOptions{FS: fs, Label: strings.TrimSpace(m.label.Value()), Zero: m.zero}
		steps, err := usb.FormatPlan(d, opts, m.user)
		if err != nil {
			m.formErr = err.Error()
			return nil
		}
		body := append([]string{ui.Bad.Render("這支碟上的所有資料都會被清除，無法復原。"), ""}, diskSummary(d)...)
		body = append(body, contentsPreview(d)...)
		body = append(body, "", "清除後："+ui.Heading.Render(fs.Name)+"，名稱「"+opts.Label+"」")
		if opts.Zero {
			body = append(body, ui.Warning.Render("整支寫零：約需 "+estimate(d.Size, 25)+"，視碟子速度而定"))
		} else {
			body = append(body, ui.Faint.Render("沒有整支寫零：資料用救援軟體仍有機會救回。要送人或丟掉請選寫零"))
		}
		return m.confirmPlan(confirm{title: "清除並格式化 " + d.Path, steps: steps, danger: true, body: body})
	}
}

// --- rename / image input ------------------------------------------------------

func (m *Model) openImageInput() {
	m.input = textinput.New()
	m.input.Placeholder = "例如 ~/Downloads/ubuntu-24.04.iso"
	m.input.Width = 60
	m.input.Focus()
	m.inputErr = ""
	m.isoList = findImages(m.home)
	m.isoCursor = -1
	m.scr = scrInput
}

// findImages lists .iso and .img files in the usual download places.
func findImages(home string) []string {
	var out []string
	for _, dir := range []string{"Downloads", "下載", "", "iso", "ISO"} {
		for _, ext := range []string{"*.iso", "*.img", "*.ISO"} {
			matches, _ := filepath.Glob(filepath.Join(home, dir, ext))
			out = append(out, matches...)
		}
	}
	sort.Strings(out)
	uniq := out[:0]
	for i, p := range out {
		if i == 0 || p != out[i-1] {
			uniq = append(uniq, p)
		}
	}
	if len(uniq) > 8 {
		uniq = uniq[:8]
	}
	return uniq
}

func (m *Model) keyInput(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	d, ok := m.selected()
	if !ok {
		m.scr = scrList
		return nil
	}
	switch key {
	case "esc":
		m.scr = scrActions
		return nil
	case "tab", "down":
		if len(m.isoList) > 0 {
			m.isoCursor = (m.isoCursor + 1) % len(m.isoList)
			m.input.SetValue(m.isoList[m.isoCursor])
			m.input.CursorEnd()
		}
		return nil
	case "shift+tab", "up":
		if len(m.isoList) > 0 {
			m.isoCursor = (m.isoCursor + len(m.isoList) - 1) % len(m.isoList)
			m.input.SetValue(m.isoList[m.isoCursor])
			m.input.CursorEnd()
		}
		return nil
	case "enter":
		v := strings.TrimSpace(m.input.Value())
		if m.pending == actRename {
			steps, err := usb.LabelPlan(m.part, v)
			if err != nil {
				m.inputErr = err.Error()
				return nil
			}
			return m.confirmPlan(confirm{title: "重新命名 " + m.part.Path, steps: steps, body: []string{partLine(m.part), "", "新名稱：「" + v + "」"}})
		}
		if strings.HasPrefix(v, "~/") {
			v = filepath.Join(m.home, v[2:])
		}
		// A Windows ISO is not a hybrid image: written with dd it cannot
		// boot from UEFI, so it gets its own plan.
		if info, err := winiso.Inspect(v); err == nil {
			unattend := info.Windows11()
			return m.windowsConfirm(&winJob{disk: d, iso: v, info: info, unattend: unattend,
				work: fmt.Sprintf("/run/instrumenta/win-%d", time.Now().Unix())})
		}
		steps, err := usb.WriteImagePlan(d, v)
		if err != nil {
			m.inputErr = err.Error()
			return nil
		}
		body := append([]string{ui.Bad.Render("這支碟上的所有資料都會被映像檔覆蓋，無法復原。"), ""}, diskSummary(d)...)
		body = append(body, contentsPreview(d)...)
		body = append(body, "", "寫入："+filepath.Base(v))
		return m.confirmPlan(confirm{title: "寫入映像檔到 " + d.Path, steps: steps, danger: true, body: body})
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	m.inputErr = ""
	return cmd
}

// --- windows -------------------------------------------------------------------

// windowsConfirm builds (or rebuilds, after tab) the Windows installer
// confirmation, keeping what was typed.
func (m *Model) windowsConfirm(j *winJob) tea.Cmd {
	steps, err := usb.WindowsPlan(j.disk, usb.WindowsOptions{ISO: j.iso, Info: j.info, Unattend: j.unattend, Work: j.work})
	if err != nil {
		m.inputErr = err.Error()
		m.scr = scrInput
		return nil
	}
	typed := m.conf.typed
	keep := m.scr == scrConfirm && m.conf.win != nil
	cmd := m.confirmPlan(confirm{title: "製作 Windows 安裝隨身碟 " + j.disk.Path, steps: steps, danger: true,
		body: windowsBody(j), win: j, after: actWindows, target: j.work})
	if keep {
		m.conf.typed = typed
	}
	return cmd
}

func windowsBody(j *winJob) []string {
	i := j.info
	body := []string{ui.Bad.Render("這支碟上的所有資料都會被清除，無法復原。"), ""}
	body = append(body, diskSummary(j.disk)...)
	body = append(body, contentsPreview(j.disk)...)
	body = append(body, "",
		"映像檔　"+preview.Clean(filepath.Base(j.iso)),
		"內容　　"+i.Product()+fmt.Sprintf("，%d 個檔案，%s", i.Files, usb.HumanSize(i.Total)))
	if len(i.Editions) > 0 {
		body = append(body, "版本　　"+strings.Join(trimCommon(i.Editions), "、")+ui.Faint.Render("（安裝時再選）"))
	}
	body = append(body, "做法　　GPT＋FAT32（名稱 "+i.USBLabel()+"），UEFI 電腦與 Mac 都能開機；複製檔案，不是整個寫入")
	if i.NeedsSplit() {
		body = append(body, "　　　　"+path.Base(i.Image)+"（"+usb.HumanSize(i.ImageSize)+"）超過 FAT32 的 4 GB 上限，切成 install.swm，安裝程式一樣讀得到")
	}
	body = append(body, "")
	if j.unattend {
		body = append(body, ui.Good.Render("［✓］")+" 寫入 autounattend.xml（同 Rufus 的選項）　"+ui.Faint.Render("tab 關閉 · ctrl+o 看完整內容"),
			"　　・跳過 TPM 2.0、安全開機、CPU、記憶體檢查"+ui.Faint.Render("　LabConfig\\Bypass{TPM,SecureBoot,CPU,RAM}Check=1"),
			"　　・允許本機帳戶，不需 Microsoft 帳戶與網路"+ui.Faint.Render("　OOBE\\BypassNRO=1"),
			"　　・不自動啟用 BitLocker 裝置加密"+ui.Faint.Render("　BitLocker\\PreventDeviceEncryption=1"),
			ui.Faint.Render("　　不選版本、不填金鑰、不動硬碟、不建帳號：這些安裝時自己選。"))
	} else {
		body = append(body, "［　］ 寫入 autounattend.xml　"+ui.Faint.Render("tab 開啟（舊電腦裝 Windows 11 需要它跳過 TPM／CPU 檢查）"))
	}
	body = append(body, "",
		ui.Faint.Render("開機：Mac 開機時按住 Option，選「EFI Boot」。"),
		ui.Faint.Render("新版（白色）安裝畫面若仍擋下硬體檢查，改選「舊版安裝程式（Previous version of Setup）」。"))
	return body
}

// trimCommon drops a prefix every name shares, e.g. "Windows 11 ".
func trimCommon(names []string) []string {
	if len(names) < 2 {
		return names
	}
	p := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, p) {
			p = p[:len(p)-1]
		}
	}
	if i := strings.LastIndex(p, " "); i >= 0 {
		p = p[:i+1]
	} else {
		p = ""
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.TrimPrefix(n, p)
	}
	return out
}

// --- health ------------------------------------------------------------------

func (m *Model) healthConfirm(d usb.Disk) tea.Cmd {
	body := healthReport(d)
	steps, err := usb.ReadTestPlan(d)
	if err != nil {
		// A dead or offline drive: only the report.
		// healthReport already explains why; the error would repeat it.
		m.conf = confirm{title: "健康檢查 " + d.Path, body: body}
		m.scr = scrConfirm
		return nil
	}
	body = append(body, "", "按 enter 從頭到尾讀一遍整支碟（不會改動資料），約需 "+estimate(d.Size, 30)+"。",
		ui.Faint.Render("讀到壞掉的區域會停下並標出位置；壞區附近可能要等數十秒逾時。"),
		ui.Faint.Render("讀取測試驗不出假容量；懷疑是山寨碟請回上一頁按 t 做真實容量測試。"))
	return m.confirmPlan(confirm{title: "健康檢查 " + d.Path, steps: steps, after: actHealth, body: body})
}

func (m *Model) capacityConfirm(d usb.Disk) tea.Cmd {
	steps, err := usb.CapacityTestPlan(d)
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	body := append(diskSummary(d), "",
		"檢查這支碟是不是「假容量」：有些山寨碟只有 8 GB 的記憶體，卻對電腦謊報成 64 GB，",
		"寫超過真實容量的資料會無聲無息地壞掉，讀取測試驗不出來。",
		"",
		"會在整支碟的各個位置寫入測試資料再讀回。被寫到的區塊會先備份、測完放回去，"+ui.Good.Render("正常情況下資料不會不見")+"；",
		ui.Warning.Render("但測試中途拔掉或斷電，那些區塊就還不回去，碟上的資料可能損壞。")+"重要資料請先按 b 備份。",
		ui.Faint.Render("通常要幾分鐘，慢的碟可能到 15 分鐘以上。"))
	return m.confirmPlan(confirm{title: "真實容量測試 " + d.Path, steps: steps, after: actCapacity, body: body, danger: true})
}

// --- backup ------------------------------------------------------------------

func (m *Model) backupConfirm(p usb.Partition, src string) tea.Cmd {
	body := []string{
		partLine(p),
		"",
		ui.Faint.Render("會略過 Mac 留下的 ._*、.Spotlight-V100、.Trashes；讀不到的檔案會列出來，不會中斷。"),
	}
	m.conf = confirm{title: "備份 " + p.Path, body: body, backup: &backupJob{part: p, when: time.Now(), src: src}}
	in := textinput.New()
	in.Prompt = ""
	in.SetValue(usb.ShortDir(m.home, usb.BackupPlace(m.home)))
	in.CursorEnd()
	in.Focus()
	m.conf.typed = in
	m.scr = scrConfirm
	return textinput.Blink
}

// backupPlace is the folder in the box; empty means the documents folder.
func (m *Model) backupPlace() string {
	if v := strings.TrimSpace(m.conf.typed.Value()); v != "" {
		return usb.ExpandDir(m.home, v)
	}
	return usb.DocumentsDir(m.home)
}

// takeBackupPlace settles where the backup goes and remembers it.
func (m *Model) takeBackupPlace() bool {
	job, place := m.conf.backup, m.backupPlace()
	if err := usb.CheckBackupPlace(job.src, place); err != nil {
		m.conf.err = err.Error()
		return false
	}
	job.dst = usb.BackupDir(place, job.part.Label, job.when)
	if m.dry {
		return true
	}
	if err := os.MkdirAll(job.dst, 0o755); err != nil {
		m.conf.err = "無法在這個位置建立資料夾：" + err.Error()
		return false
	}
	// Failing to remember is no reason not to back up: the place is shown
	// again before the next one.
	_ = usb.RememberBackupPlace(m.home, place)
	return true
}

// --- confirm & run -------------------------------------------------------------

func (m *Model) confirmPlan(c confirm) tea.Cmd {
	c.missing = usb.Required(c.steps)
	c.typed = textinput.New()
	// No placeholder: a greyed-out device name reads as already typed.
	c.typed.CharLimit = 16
	c.typed.Width = 16
	if c.danger {
		c.typed.Focus()
	}
	m.conf = c
	m.scr = scrConfirm
	return textinput.Blink
}

func (m *Model) keyConfirm(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	switch key {
	case "esc":
		m.scr = scrActions
		if d, ok := m.selected(); ok {
			m.acts = actionsFor(d)
		} else {
			m.scr = scrList
		}
		return nil
	case "tab":
		if j := m.conf.win; j != nil {
			j.unattend = !j.unattend
			return m.windowsConfirm(j)
		}
		if m.conf.backup != nil {
			m.conf.typed.SetValue(usb.CompleteDir(m.home, m.conf.typed.Value()))
			m.conf.typed.CursorEnd()
			m.conf.err = ""
		}
		return nil
	case "ctrl+o":
		if j := m.conf.win; j != nil {
			m.pager = view.Text("autounattend.xml", "將寫入隨身碟根目錄的 autounattend.xml",
				winiso.Unattend(j.info.Arch, winiso.DefaultUnattend), m.w, m.h)
		}
		return nil
	case "i":
		// Until the programs are installed the plan cannot run, so the
		// name box is not in use and "i" is free to mean install.
		if len(m.conf.missing) > 0 {
			return m.pressInstall()
		}
	case "enter":
		if len(m.conf.steps) == 0 && m.conf.backup == nil {
			m.scr = scrActions
			return nil
		}
		if len(m.conf.missing) > 0 && !m.dry {
			m.conf.err = "缺少必要的程式，請先安裝"
			return nil
		}
		if m.conf.danger && strings.TrimSpace(m.conf.typed.Value()) != m.selName {
			m.conf.err = "請輸入裝置名稱「" + m.selName + "」來確認"
			return nil
		}
		if m.conf.backup != nil && !m.takeBackupPlace() {
			return nil
		}
		return m.proceed()
	}
	if m.conf.danger || m.conf.backup != nil {
		var cmd tea.Cmd
		m.conf.typed, cmd = m.conf.typed.Update(k)
		m.conf.err = ""
		return cmd
	}
	return nil
}

// pressInstall installs what the current screen lacks: the button and the
// "i" key both end up here.
func (m *Model) pressInstall() tea.Cmd {
	switch m.scr {
	case scrFormat:
		return m.installPkgs(m.formMissing(), thenStay)
	case scrConfirm:
		seen := map[string]bool{}
		var pkgs []string
		for _, pkg := range m.conf.missing {
			if pkg != "" && !seen[pkg] {
				seen[pkg] = true
				pkgs = append(pkgs, pkg)
			}
		}
		sort.Strings(pkgs)
		if len(pkgs) == 0 {
			m.conf.err = "不知道要裝哪個套件，請手動安裝"
			return nil
		}
		return m.installPkgs(pkgs, thenStay)
	}
	return nil
}

// installPkgs installs packages with apt-get, handing the terminal over
// while it runs. A dry run only shows the command.
func (m *Model) installPkgs(pkgs []string, then installThen) tea.Cmd {
	if len(pkgs) == 0 {
		return nil
	}
	if m.dry {
		m.setFlash("[dry-run] sudo apt-get install -y "+strings.Join(pkgs, " "), false)
		return nil
	}
	if !deps.CanInstall() {
		m.setFlash("這台沒有 apt-get，請用系統的套件管理員安裝："+strings.Join(pkgs, " "), true)
		return nil
	}
	return tea.ExecProcess(deps.InstallCmd(tui.App, pkgs), func(err error) tea.Msg { return installMsg{err: err, then: then} })
}

// proceed asks for the sudo password when needed, then runs the plan.
func (m *Model) proceed() tea.Cmd {
	needSudo := false
	for _, s := range m.conf.steps {
		needSudo = needSudo || s.Sudo
	}
	if needSudo && !m.dry && !sys.SudoCached() {
		return tea.ExecProcess(sys.ValidateCmd(), func(err error) tea.Msg { return sudoMsg{err} })
	}
	return m.startRun()
}

func (m *Model) startRun() tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.run = runState{
		title:   m.conf.title,
		steps:   m.conf.steps,
		status:  make([]stepStatus, len(m.conf.steps)),
		started: time.Now(),
		cancel:  cancel,
		ch:      make(chan tea.Msg, 64),
		after:   m.conf.after,
		target:  m.conf.target,
		dry:     m.dry,
	}
	m.scr = scrRun
	if job := m.conf.backup; job != nil {
		m.run.backup = job
		m.run.title = m.conf.title
		ch := m.run.ch
		go func() {
			b, f, err := usb.Measure(ctx, job.src)
			job.bytes, job.files = b, f
			ch <- measureMsg{job: job, err: err}
		}()
		return m.waitRun()
	}
	steps, dry, ch := m.run.steps, m.dry, m.run.ch
	go sys.RunPlan(ctx, steps, dry, func(ev sys.Event) { ch <- evtMsg{ev} })
	return m.waitRun()
}

func (m *Model) startBackup(job *backupJob) tea.Cmd {
	m.run.total = job.bytes
	if m.dry {
		m.run.lines = append(m.run.lines, "[dry-run] 會複製 "+usb.HumanSize(job.bytes)+"（"+itoa(job.files)+" 個檔案）到 "+job.dst)
		m.run.finish(nil)
		return nil
	}
	ctx, ch := m.run.ctx(), m.run.ch
	go func() {
		r, err := usb.Backup(ctx, job.src, job.dst, func(p usb.BackupProgress) {
			select {
			case ch <- backupProgMsg{p}:
			default: // drop progress when the screen is behind
			}
		})
		ch <- backupDoneMsg{r, err}
	}()
	return m.waitRun()
}

func (m *Model) waitRun() tea.Cmd {
	ch := m.run.ch
	return func() tea.Msg { return <-ch }
}

func (m *Model) onEvent(ev sys.Event) tea.Cmd {
	var watch tea.Cmd // starts sampling I/O when a Watch step begins
	r := &m.run
	if ev.Finished {
		r.finish(ev.Err)
		// "target is busy": find out who is in the way, while they still are.
		if ev.Err != nil && strings.Contains(ev.Err.Error(), "target is busy") {
			for i, st := range r.status {
				if st == stFailed && r.steps[i].Args[0] == "umount" {
					r.busy = r.steps[i].Args[len(r.steps[i].Args)-1]
					r.holders = usb.Holders(r.busy)
				}
			}
		}
		if ev.Err == nil && !r.dry {
			switch r.after {
			case actBrowse:
				m.part.Mounts = []string{r.target}
				return tea.Batch(scan, m.openBrowser(r.target, m.part))
			case actBackup:
				m.part.Mounts = []string{r.target}
				return tea.Batch(scan, m.backupConfirm(m.part, r.target))
			}
		}
		return scan
	}
	if ev.Step < len(r.status) {
		r.cur = ev.Step
		if r.status[ev.Step] == stPending {
			r.status[ev.Step] = stRunning
			r.stepStart = time.Now()
			if dev := r.steps[ev.Step].Watch; dev != "" {
				r.io = ioWatch{}
				r.io.sample(dev)
				watch = ioTick()
			}
		}
		if ev.Line != "" {
			r.lines = append(r.lines, ev.Line)
			if len(r.lines) > 200 {
				r.lines = r.lines[len(r.lines)-200:]
			}
		}
		if ev.Bytes > 0 {
			r.bytes = ev.Bytes
			r.total = r.steps[ev.Step].Progress
		}
		if ev.Done {
			switch {
			case ev.Skipped:
				r.status[ev.Step] = stSkipped
			case ev.Err != nil:
				r.status[ev.Step] = stFailed
				r.lines = append(r.lines, "✗ "+ev.Err.Error())
			default:
				r.status[ev.Step] = stDone
			}
		}
	}
	return tea.Batch(m.waitRun(), watch)
}

func (m *Model) keyRun(key string) tea.Cmd {
	r := &m.run
	if !r.finished {
		if key == "esc" || key == "q" {
			if r.cancelAsked {
				r.cancelNow()
			} else {
				r.cancelAsked = true
			}
		}
		return nil
	}
	if key == "enter" || key == "esc" || key == "q" {
		m.scr = scrList
		return scan
	}
	return nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

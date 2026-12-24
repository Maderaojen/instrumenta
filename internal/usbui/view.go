package usbui

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/Maderaojen/instrumenta/internal/usb"
	"github.com/Maderaojen/specula/deps"
	"github.com/Maderaojen/specula/ui"
)

// --- actions -----------------------------------------------------------------

func actionsFor(d usb.Disk) []actionItem {
	mountable := d.Mountable()
	anyMounted := len(d.MountPoints()) > 0
	anyUnmounted := false
	renamable := false
	for _, p := range mountable {
		if !p.Mounted() {
			anyUnmounted = true
		}
		if prog, _ := usb.LabelTool(p.FSType); prog != "" {
			renamable = true
		}
	}
	dead := ""
	switch {
	case d.Dead():
		dead = "這支碟讀不到儲存空間"
	case d.Offline():
		dead = "系統已停用這支碟，請卸載後拔掉重插"
	}
	roWhy := cond(d.ReadOnly, "這支碟防寫中（唯讀），寫不進去；按 c 看說明")
	noFS := dead
	if noFS == "" && len(mountable) == 0 {
		noFS = "系統沒偵測到檔案系統：剛格式化過請按 p 重新偵測，確定是空的才清除"
	}
	items := []actionItem{
		{act: actBrowse, key: "o", name: "查看內容", desc: "瀏覽檔案（沒掛載會先掛載）", disabled: noFS},
		{act: actMount, key: "m", name: "掛載", desc: "掛到 /media/" + usb.CurrentUser().Name + "/<名稱>", disabled: first(noFS, cond(!anyUnmounted, "都已掛載"))},
		// Unmounting an offline drive is what lets it be pulled out cleanly.
		{act: actUnmount, key: "u", name: "卸載", desc: "卸載所有分割區", disabled: first(cond(d.Dead(), dead), cond(!anyMounted, "沒有掛載中的分割區"))},
		{act: actBackup, key: "b", name: "備份到電腦", desc: "複製內容到這台電腦，可以選位置", disabled: noFS},
		{act: actHealth, key: "c", name: "健康檢查", desc: "錯誤紀錄、連線速度，可整支讀取測試"},
		{act: actCapacity, key: "t", name: "真實容量測試", desc: "檢查是不是假容量的山寨碟（f3probe）", disabled: first(dead, roWhy)},
		{act: actFormat, key: "w", name: "清除並格式化", desc: "exFAT／FAT32／NTFS／ext4，可整支寫零", disabled: first(dead, roWhy), danger: true},
		{act: actRename, key: "n", name: "重新命名", desc: "修改碟的名稱", disabled: first(noFS, roWhy, cond(!renamable, "這種格式不支援改名"))},
		{act: actImage, key: "i", name: "製作開機碟", desc: "把 ISO 寫成開機碟；Windows ISO 會自動改用 UEFI／Mac 能開機的做法", disabled: first(dead, roWhy), danger: true},
		{act: actEject, key: "e", name: "安全退出", desc: "卸載並切斷電源，可直接拔除", disabled: dead},
		{act: actProbe, key: "p", name: "重新偵測", desc: "請系統重新讀取碟上的分割區與檔案系統（格式化、改名後顯示不對時用）", disabled: dead},
	}
	return items
}

func first(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func cond(b bool, s string) string {
	if b {
		return s
	}
	return ""
}

// --- descriptions --------------------------------------------------------------

func status(d usb.Disk) (string, lipgloss.Style) {
	switch {
	case d.Dead():
		return "損壞：讀不到儲存空間", ui.Bad
	case d.Offline():
		return "系統已停用（離線）", ui.Bad
	case d.ReadOnly:
		return "防寫（唯讀）", ui.Warning
	case d.IOErrors > 0:
		return fmt.Sprintf("%d 次讀寫錯誤", d.IOErrors), ui.Bad
	case d.Resets > 0:
		return fmt.Sprintf("連線重置 %d 次", d.Resets), ui.Warning
	case d.SlowLink():
		return "USB3 只跑 USB2 速度", ui.Warning
	case d.IOErrors < 0:
		return "未知（讀不到核心紀錄）", ui.Faint
	}
	return "正常", ui.Good
}

func diskSummary(d usb.Disk) []string {
	model := strings.TrimSpace(d.Vendor + " " + d.Model)
	lines := []string{ui.Heading.Render(d.Path) + "  " + model + "  " + usb.HumanSize(d.Size)}
	for _, p := range d.Parts {
		lines = append(lines, "  "+partLine(p))
	}
	if len(d.Parts) == 0 {
		lines = append(lines, ui.Faint.Render("  （沒有分割區）"))
	}
	return lines
}

func partLine(p usb.Partition) string {
	fs := p.FSType
	if fs == "" {
		fs = "—"
	}
	s := ui.Fit(p.Name, 6) + " " + ui.Fit(fs, 8) + " " + ui.Fit(orDash(p.Label), 18) + " " + ui.FitLeft(usb.HumanSize(p.Size), 6)
	if p.Mounted() {
		s += "  " + ui.Good.Render("已掛載 "+p.MountPoint())
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// contentsPreview lists the top of each mounted filesystem, so the user sees
// what a wipe would destroy.
func contentsPreview(d usb.Disk) []string {
	var out []string
	unmounted := false
	for _, p := range d.Mountable() {
		if !p.Mounted() {
			unmounted = true
			continue
		}
		des, err := os.ReadDir(p.MountPoint())
		if err != nil {
			continue
		}
		var names []string
		for _, de := range des {
			n := de.Name()
			if strings.HasPrefix(n, ".") || n == "lost+found" {
				continue
			}
			if de.IsDir() {
				n += "/"
			}
			names = append(names, n)
		}
		sort.Strings(names)
		head := "內容（" + p.Name + "）："
		if len(names) == 0 {
			out = append(out, "", head+ui.Faint.Render("空的"))
			continue
		}
		more := ""
		if len(names) > 6 {
			more = fmt.Sprintf(" …等 %d 項", len(names))
			names = names[:6]
		}
		out = append(out, "", head+strings.Join(names, "  ")+more)
	}
	if unmounted {
		out = append(out, ui.Faint.Render("（有分割區沒掛載，看不到內容；要確認請先按 esc，用「查看內容」）"))
	}
	return out
}

func healthReport(d usb.Disk) []string {
	st, style := status(d)
	lines := []string{ui.Heading.Render(d.Path) + "  " + strings.TrimSpace(d.Vendor+" "+d.Model), ""}
	lines = append(lines, "狀態　　"+style.Render(st))
	lines = append(lines, "容量　　"+usb.HumanSize(d.Size))
	speed := usb.SpeedText(d.SpeedMbps)
	if d.Product != "" {
		speed += "（" + d.Product + "）"
	}
	if d.SlowLink() {
		speed += "  " + ui.Warning.Render("沒跑到 USB3：插到底或換孔試試")
	}
	lines = append(lines, "速度　　"+speed+"  "+ui.Faint.Render("埠 "+orDash(d.Port)))
	switch {
	case d.IOErrors < 0:
		lines = append(lines, "錯誤　　"+ui.Faint.Render("讀不到核心紀錄（需要 adm 群組或 root）"))
	case d.IOErrors == 0 && d.Resets == 0:
		lines = append(lines, "錯誤　　"+ui.Good.Render("插上以來沒有讀寫錯誤"))
	default:
		lines = append(lines, "錯誤　　"+ui.Bad.Render(fmt.Sprintf("插上以來 %d 次讀寫錯誤、%d 次連線重置", d.IOErrors, d.Resets)))
	}
	switch {
	case d.Dead():
		lines = append(lines, "", ui.Bad.Render("控制器有回應，但讀不到快閃記憶體：這是隨身碟損壞的典型症狀，換孔、換電腦通常也一樣。"))
	case d.Offline():
		lines = append(lines, "", ui.Bad.Render("讀取時碟子一直沒有回應，系統錯誤處理失敗，已把它停用（offline）。"),
			"清單裡雖然還看得到、也可能還顯示已掛載，但所有讀寫都會被拒絕。",
			"要再用：先按 u 卸載，拔掉重插。重插後若讀到同一區又出錯，這支碟就不適合再用了。")
	case d.ReadOnly:
		lines = append(lines, "", ui.Warning.Render("這支碟回報「防寫」（Write Protect），只能讀、不能寫：無法格式化、改名或寫入映像。"),
			"1. 先看側邊有沒有防寫小開關（常標成鎖頭），切到另一邊再重插。",
			"2. 沒有開關：多半是主控晶片偵測到快閃記憶體老化，把自己鎖成唯讀以保護資料，軟體解不開。",
			"   資料還讀得到，需要的話先按 b 備份。要確保別人拿不到資料，只能物理破壞記憶體晶片。")
	case d.IOErrors > 0:
		lines = append(lines, "", ui.Warning.Render("有讀寫錯誤代表碟上有壞掉的區域，或連線不穩。不建議再存放重要資料。"))
	}
	lines = append(lines, "", ui.Faint.Render("隨身碟大多不支援 SMART，看不到「健康度百分比」；要確定好壞只能整支讀一遍。"))
	return lines
}

// --- view --------------------------------------------------------------------

func (m *Model) View() string {
	if m.pager != nil {
		return m.pager.View()
	}
	if m.scr == scrBrowse && m.bw != nil {
		return m.bw.View()
	}
	var body string
	switch m.scr {
	case scrList:
		body = m.viewList()
	case scrActions:
		body = m.viewActions()
	case scrPick:
		body = m.viewPick()
	case scrFormat:
		body = m.viewFormat()
	case scrInput:
		body = m.viewInput()
	case scrConfirm:
		body = m.viewConfirm()
	case scrRun:
		body = m.viewRun()
	}
	lines := strings.Split(body, "\n")
	footer := lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	max := m.h - 3
	if max < 1 {
		max = 1
	}
	// Too tall for the terminal: cut the middle, never the end, where the
	// input box, the error and the result are.
	if len(lines) > max {
		const tail = 5
		if max > tail+2 {
			cut := len(lines) - max + 1
			head := lines[:max-tail-1]
			rest := lines[len(head)+cut:]
			lines = append(append(head, ui.Faint.Render(fmt.Sprintf("  …（視窗太小，略過 %d 行；放大視窗可看全部）", cut))), rest...)
		} else {
			lines = lines[len(lines)-max:]
		}
	}
	for len(lines) < max {
		lines = append(lines, "")
	}
	flash := ""
	if m.flash != "" {
		if m.flashBad {
			flash = ui.Bad.Render(m.flash)
		} else {
			flash = ui.Good.Render(m.flash)
		}
	}
	out := m.header() + "\n" + strings.Join(lines, "\n") + "\n" + flash + "\n" + footer
	m.btnY = ui.ButtonRow(out)
	return out
}

func (m *Model) header() string {
	left := ui.Title.Render("instrumenta · USB 隨身碟")
	right := ""
	if m.dry {
		right = ui.Warning.Render("DRY-RUN：只顯示指令，不會執行") + "  "
	}
	if !m.scanned.IsZero() {
		right += ui.Faint.Render("更新於 " + m.scanned.Format("15:04:05"))
	}
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) viewList() string {
	var b strings.Builder
	b.WriteString("\n")
	if m.scanErr != nil {
		b.WriteString(ui.Bad.Render("掃描失敗："+m.scanErr.Error()) + "\n")
	}
	if len(m.disks) == 0 {
		b.WriteString(ui.Faint.Render("  沒有偵測到 USB 隨身碟。插上後會自動出現。") + "\n")
		b.WriteString("\n" + ui.Help("r", "重新整理", "q", "離開"))
		return b.String()
	}
	// Columns: device, name, model, size, used, speed, status.
	nameW := 18
	modelW := 18
	hdr := "  " + ui.Fit("裝置", 6) + " " + ui.Fit("名稱", nameW) + " " + ui.Fit("型號", modelW) + " " +
		ui.FitLeft("容量", 6) + "  " + ui.Fit("已用", 22) + " " + ui.FitLeft("速度", 5) + "  狀態"
	b.WriteString(ui.Faint.Render(hdr) + "\n")
	for i, d := range m.disks {
		used := ui.Faint.Render(ui.Fit("未掛載", 22))
		if u, size, ok := d.Used(); ok && size > 0 {
			frac := float64(u) / float64(size)
			used = ui.Bar(frac, 8, ui.UsageColour(frac)) + " " + ui.Fit(fmt.Sprintf("%3.0f%% %s", frac*100, usb.HumanSize(u)), 13)
		} else if d.Dead() {
			used = ui.Fit("—", 22)
		}
		st, style := status(d)
		cursor := "  "
		row := ui.Fit(d.Name, 6) + " " + ui.Fit(orDash(d.DisplayName()), nameW) + " " + ui.Fit(strings.TrimSpace(d.Model), modelW) + " " +
			ui.FitLeft(usb.HumanSize(d.Size), 6) + "  "
		tail := " " + ui.FitLeft(usb.SpeedText(d.SpeedMbps), 5) + "  "
		if i == m.list.Cursor {
			cursor = ui.Key.Render("▸ ")
			row = ui.Selected.Render(row)
		}
		b.WriteString(cursor + row + used + tail + style.Render(st) + "\n")
	}
	if d, ok := m.selected(); ok {
		b.WriteString("\n")
		box := append([]string{}, diskSummary(d)...)
		for _, p := range d.Parts {
			if p.Usage {
				size := p.FSUsed + p.FSAvail
				frac := float64(p.FSUsed) / float64(size)
				box = append(box, "  "+ui.Fit(p.Name, 6)+" "+ui.Bar(frac, 24, ui.UsageColour(frac))+
					fmt.Sprintf(" %s / %s（%.0f%%），剩 %s", usb.HumanSize(p.FSUsed), usb.HumanSize(size), frac*100, usb.HumanSize(p.FSAvail)))
			}
		}
		st, style := status(d)
		if st != "正常" {
			box = append(box, "  "+style.Render("⚠ "+st)+ui.Faint.Render("　按 c 看健康檢查"))
		}
		b.WriteString(ui.Box.Width(min(m.w-2, 100)).Render(strings.Join(box, "\n")) + "\n")
	}
	b.WriteString(ui.Help("↑↓", "選擇", "enter", "操作", "o", "查看", "m", "掛載", "u", "卸載", "w", "清除", "c", "健康", "e", "退出", "r", "重新整理", "q", "離開"))
	return b.String()
}

func (m *Model) viewActions() string {
	d, _ := m.selected()
	var b strings.Builder
	b.WriteString("\n" + strings.Join(diskSummary(d), "\n") + "\n\n")
	for i, a := range m.acts {
		cursor := "  "
		name := ui.Fit(a.name, 14)
		if a.danger {
			name = ui.Bad.Render(name)
		}
		line := ui.Key.Render(a.key) + "  " + name + " " + ui.Faint.Render(a.desc)
		if a.disabled != "" {
			line = ui.Faint.Render(a.key + "  " + ui.Fit(a.name, 14) + " " + a.disabled)
		}
		if i == m.actList.Cursor {
			cursor = ui.Key.Render("▸ ")
			if a.disabled == "" {
				line = ui.Key.Render(a.key) + "  " + ui.Selected.Render(ui.Fit(a.name, 14)) + " " + a.desc
			}
		}
		b.WriteString(cursor + line + "\n")
	}
	b.WriteString(ui.Help("↑↓", "選擇", "enter", "執行", "字母", "直接執行", "esc", "返回"))
	return b.String()
}

func (m *Model) viewPick() string {
	var b strings.Builder
	b.WriteString("\n" + ui.Heading.Render("選擇分割區") + "\n\n")
	for i, p := range m.parts {
		cursor := "  "
		line := partLine(p)
		if i == m.partList.Cursor {
			cursor = ui.Key.Render("▸ ")
			line = ui.Selected.Render(ui.Fit(p.Name, 6)) + line[len(ui.Fit(p.Name, 6)):]
		}
		b.WriteString(cursor + line + "\n")
	}
	b.WriteString(ui.Help("↑↓", "選擇", "enter", "確定", "esc", "返回"))
	return b.String()
}

func (m *Model) viewFormat() string {
	d, _ := m.selected()
	var b strings.Builder
	b.WriteString("\n" + ui.Bad.Render("清除並格式化") + "  " + strings.Join(diskSummary(d)[:1], "") + "\n\n")
	mark := func(f int) string {
		if m.field == f {
			return ui.Key.Render("▸ ")
		}
		return "  "
	}
	b.WriteString(mark(0) + "格式\n")
	for i, fs := range usb.Filesystems {
		radio := "○"
		name := ui.Fit(fs.Name, 6)
		if i == m.fsIdx {
			radio = ui.Key.Render("●")
			name = ui.Heading.Render(name)
		}
		note := ui.Faint.Render(fs.Note)
		if !haveMkfs(fs) {
			note += " " + ui.Warning.Render("未安裝")
		}
		b.WriteString("    " + radio + " " + name + " " + note + "\n")
	}
	if pkgs := m.formMissing(); len(pkgs) > 0 {
		b.WriteString("\n    " + ui.Warning.Render("格式化成 "+usb.Filesystems[m.fsIdx].Name+" 需要 "+usb.Filesystems[m.fsIdx].Mkfs+"，這台還沒裝。") + "\n")
		b.WriteString("    " + installButton(pkgs) + "  " + ui.Faint.Render("按 i 或用滑鼠點；按 enter 會先安裝再繼續") + "\n")
	}
	b.WriteString("\n" + mark(1) + "名稱  " + m.label.View() + ui.Faint.Render(fmt.Sprintf("  最多 %d 字", usb.Filesystems[m.fsIdx].MaxLabel)) + "\n")
	box := "[ ]"
	if m.zero {
		box = ui.Key.Render("[x]")
	}
	b.WriteString("\n" + mark(2) + box + " 整支寫零（確實抹除，送人或丟掉前用；約 " + estimate(d.Size, 25) + "）\n")
	if m.formErr != "" {
		b.WriteString("\n" + ui.Bad.Render(m.formErr) + "\n")
	}
	b.WriteString(ui.Help("tab/↑↓", "切換欄位", "←→", "選格式", "空白", "勾選", "enter", "下一步", "esc", "返回"))
	return b.String()
}

// busyHelp explains a busy mount: who is inside it and what to do.
func busyHelp(mount string, holders []usb.Holder) string {
	lines := []string{ui.Warning.Render("有程式還在使用 " + mount + "，系統不讓卸載：")}
	shell := false
	for _, h := range holders {
		lines = append(lines, "  • "+h.Describe())
		if h.How == "cwd" && (h.Name == "bash" || h.Name == "zsh" || h.Name == "fish" || h.Name == "sh") {
			shell = true
		}
	}
	if len(holders) == 0 {
		lines = append(lines, "  • 找不到是誰（可能是別的使用者或系統服務）。可以用 sudo fuser -vm "+mount+" 查")
	}
	if shell {
		lines = append(lines, "", "到那個終端機輸入 "+ui.Key.Render("cd ~")+" 離開碟子，再回來按 u 卸載。")
	} else {
		lines = append(lines, "", "關掉這些程式（或讓它們離開碟子）後，再按 u 卸載。")
	}
	return strings.Join(lines, "\n")
}

func haveMkfs(fs usb.Filesystem) bool { return deps.Have(fs.Mkfs) }

func installButton(pkgs []string) string { return ui.InstallButton(pkgs) }

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func (m *Model) viewInput() string {
	var b strings.Builder
	b.WriteString("\n")
	if m.pending == actRename {
		b.WriteString(ui.Heading.Render("重新命名") + "  " + partLine(m.part) + "\n\n")
		b.WriteString("新名稱  " + m.input.View() + "\n")
	} else {
		d, _ := m.selected()
		b.WriteString(ui.Bad.Render("製作開機碟") + "  " + strings.Join(diskSummary(d)[:1], "") + "\n\n")
		b.WriteString("映像檔路徑  " + m.input.View() + "\n")
		if len(m.isoList) > 0 {
			b.WriteString("\n" + ui.Faint.Render("找到的映像檔（tab 選擇）：") + "\n")
			for i, p := range m.isoList {
				cursor := "  "
				line := strings.Replace(p, m.home, "~", 1)
				if fi, err := os.Stat(p); err == nil {
					line += ui.Faint.Render("  " + usb.HumanSize(fi.Size()))
				}
				if i == m.isoCursor {
					cursor = ui.Key.Render("▸ ")
				}
				b.WriteString("  " + cursor + line + "\n")
			}
		}
	}
	if m.inputErr != "" {
		b.WriteString("\n" + ui.Bad.Render(m.inputErr) + "\n")
	}
	b.WriteString(ui.Help("enter", "下一步", "tab", "選擇", "esc", "返回"))
	return b.String()
}

func (m *Model) viewConfirm() string {
	c := &m.conf
	var b strings.Builder
	title := ui.Heading.Render(c.title)
	if c.danger {
		title = ui.Bad.Render(c.title)
	}
	b.WriteString("\n" + title + "\n\n")
	content := strings.Join(c.body, "\n")
	if c.danger {
		content = ui.DangerBox.Width(min(m.w-2, 100)).Render(content)
	}
	b.WriteString(content + "\n")
	if len(c.steps) > 0 {
		b.WriteString("\n" + ui.Faint.Render("將執行：") + "\n")
		for _, s := range c.steps {
			b.WriteString(ui.Faint.Render("  $ "+s.String()) + "\n")
		}
	}
	if len(c.missing) > 0 {
		var names []string
		for prog, pkg := range c.missing {
			names = append(names, prog+"（"+orDash(pkg)+"）")
		}
		sort.Strings(names)
		var pkgs []string
		for _, pkg := range c.missing {
			if pkg != "" && !containsStr(pkgs, pkg) {
				pkgs = append(pkgs, pkg)
			}
		}
		sort.Strings(pkgs)
		b.WriteString("\n" + ui.Warning.Render("缺少："+strings.Join(names, "、")) + "\n")
		b.WriteString(installButton(pkgs) + "  " + ui.Faint.Render("按 i 或用滑鼠點") + "\n")
	}
	if c.backup != nil {
		b.WriteString("\n" + m.viewBackupPlace())
	}
	if c.err != "" {
		b.WriteString("\n" + ui.Bad.Render(c.err) + "\n")
	}
	switch {
	case c.backup != nil:
		b.WriteString(ui.Help("enter", "開始備份", "tab", "補完路徑", "esc", "取消"))
	case len(c.steps) == 0:
		b.WriteString(ui.Help("esc", "返回"))
	case c.danger:
		b.WriteString("\n輸入裝置名稱 " + ui.Bad.Render(m.selName) + " 確認：" + c.typed.View() + "\n")
		b.WriteString(ui.Help("enter", "執行", "esc", "取消"))
	default:
		b.WriteString(ui.Help("enter", "開始", "esc", "取消"))
	}
	return b.String()
}

// viewBackupPlace is the box for the folder, and what follows from it.
func (m *Model) viewBackupPlace() string {
	job, place := m.conf.backup, m.backupPlace()
	in := m.conf.typed
	in.Width = max(min(m.w-2, 100)-10, 10)
	s := "存到  " + in.View() + "\n"
	s += ui.Faint.Render("      備份會放在 "+usb.ShortDir(m.home, usb.BackupDir(place, job.part.Label, job.when))) + "\n"
	at := usb.ExistingDir(place)
	if at != place {
		s += ui.Faint.Render("      資料夾還不存在，會自動建立") + "\n"
	}
	if free, ok := freeSpace(at); ok && job.part.Usage && job.part.FSUsed > free {
		s += ui.Bad.Render("      這裡只剩 "+usb.HumanSize(free)+"，放不下 "+usb.HumanSize(job.part.FSUsed)) + "\n"
	} else if ok {
		s += ui.Faint.Render("      這裡可用 "+usb.HumanSize(free)) + "\n"
	}
	return s
}

func (m *Model) viewRun() string {
	r := &m.run
	var b strings.Builder
	b.WriteString("\n" + ui.Heading.Render(r.title) + "\n\n")
	if r.backup != nil {
		b.WriteString(m.viewBackupRun())
	}
	for i, s := range r.steps {
		var icon string
		switch r.status[i] {
		case stPending:
			icon = ui.Faint.Render("○")
		case stRunning:
			icon = m.spin.View()
		case stDone:
			icon = ui.Good.Render("✓")
		case stFailed:
			if s.Optional {
				icon = ui.Warning.Render("!")
			} else {
				icon = ui.Bad.Render("✗")
			}
		case stSkipped:
			icon = ui.Faint.Render("–")
		}
		b.WriteString(" " + icon + " " + s.Desc + "\n")
		if r.status[i] == stRunning && s.Progress > 0 {
			b.WriteString("   " + m.progressLine(r.bytes, s.Progress, r.stepStart) + "\n")
		}
		if r.status[i] == stRunning && s.Watch != "" {
			b.WriteString("   " + ioLine(r.io, r.stepStart) + "\n")
		}
	}
	// The last lines of output.
	keep := m.h - len(r.steps) - 14
	if keep < 3 {
		keep = 3
	}
	lines := r.lines
	if len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	if len(lines) > 0 {
		b.WriteString("\n")
		for _, l := range lines {
			b.WriteString(ui.Faint.Render("  "+ui.Trunc(l, m.w-4)) + "\n")
		}
	}
	b.WriteString("\n")
	if !r.finished {
		if r.cancelAsked {
			b.WriteString(ui.Warning.Render("再按一次 esc 取消（進行中的寫入會中斷，碟子可能留在一半的狀態）") + "\n")
		}
		b.WriteString(ui.Help("esc", "取消", "已經過", duration(time.Since(r.started))))
		return b.String()
	}
	b.WriteString(m.resultText() + "\n")
	b.WriteString(ui.Help("enter", "回到清單"))
	return b.String()
}

func (m *Model) viewBackupRun() string {
	r := &m.run
	var b strings.Builder
	job := r.backup
	b.WriteString("從 " + job.src + "\n到 " + ui.Heading.Render(job.dst) + "\n\n")
	if job.bytes == 0 && !r.finished {
		b.WriteString(" " + m.spin.View() + " 計算要複製的大小…\n")
		return b.String()
	}
	if !r.finished {
		b.WriteString("   " + m.progressLine(r.bytes, job.bytes, r.started) + "\n")
		b.WriteString(ui.Faint.Render(fmt.Sprintf("   %d / %d 個檔案  %s", r.files, job.files, ui.Trunc(r.current, m.w-30))) + "\n")
	}
	return b.String()
}

func (m *Model) progressLine(done, total int64, since time.Time) string {
	frac := 0.0
	if total > 0 {
		frac = float64(done) / float64(total)
	}
	w := m.w - 50
	if w > 40 {
		w = 40
	}
	if w < 10 {
		w = 10
	}
	line := ui.Bar(frac, w, ui.Accent) + fmt.Sprintf(" %5.1f%%  %s / %s", frac*100, usb.HumanSize(done), usb.HumanSize(total))
	el := time.Since(since).Seconds()
	if el > 2 && done > 0 {
		rate := float64(done) / el
		line += fmt.Sprintf("  %s/s", usb.HumanSize(int64(rate)))
		if rate > 0 && total > done {
			line += "  剩 " + duration(time.Duration(float64(total-done)/rate)*time.Second)
		}
	}
	return line
}

func (m *Model) resultText() string {
	r := &m.run
	if r.dry {
		return ui.Warning.Render("DRY-RUN：以上指令都沒有執行。")
	}
	if r.backupResult != nil {
		res := r.backupResult
		s := fmt.Sprintf("已複製 %d 個檔案，共 %s，到 %s", res.Files, usb.HumanSize(res.Bytes), r.backup.dst)
		if r.err != nil {
			return ui.Bad.Render("備份中斷："+r.err.Error()) + "\n" + s
		}
		if len(res.Failed) > 0 {
			s = ui.Good.Render("✓ "+s) + "\n" + ui.Warning.Render(fmt.Sprintf("%d 個項目沒複製到：", len(res.Failed)))
			for i, f := range res.Failed {
				if i == 5 {
					s += "\n  …"
					break
				}
				s += "\n  " + f
			}
			return s
		}
		return ui.Good.Render("✓ " + s)
	}
	if r.after == actWindows {
		if r.err != nil {
			return ui.Bad.Render("✗ 失敗："+r.err.Error()) + "\n" +
				"ISO 和隨身碟可能還掛在暫時的位置，可以這樣卸載：\n  sudo umount " + r.target + "/usb " + r.target + "/iso"
		}
		return ui.Good.Render("✓ Windows 安裝隨身碟做好了（"+duration(r.ended.Sub(r.started))+"）。") + "\n" +
			"接到要安裝的電腦；Mac 開機時按住 Option，選「EFI Boot」。可以直接拔除（已卸載）。"
	}
	if r.after == actCapacity {
		return capacityResult(usb.ParseF3Probe(strings.Join(r.lines, "\n")), r.err)
	}
	if r.after == actHealth {
		if r.err != nil {
			where := ""
			if r.total > 0 {
				where = fmt.Sprintf("讀到 %s（約 %.0f%% 的位置）時", usb.HumanSize(r.bytes), float64(r.bytes)/float64(r.total)*100)
			}
			return ui.Bad.Render("✗ "+where+"讀取失敗。") + "\n" +
				"這支碟有壞掉的區域，不建議再存放重要資料。要繼續用，至少避免放唯一的一份。"
		}
		return ui.Good.Render("✓ 整支讀取完成，沒有錯誤（花了 " + duration(r.ended.Sub(r.started)) + "）。")
	}
	if r.err != nil {
		s := ui.Bad.Render("✗ 失敗：" + r.err.Error())
		if r.busy != "" {
			s += "\n\n" + busyHelp(r.busy, r.holders)
		}
		return s
	}
	return ui.Good.Render("✓ 完成（" + duration(r.ended.Sub(r.started)) + "）")
}

func capacityResult(c usb.CapacityResult, err error) string {
	sizes := ""
	if c.Usable != "" {
		sizes = "\n實際可用 " + c.Usable + "，標示 " + c.Announced
	}
	switch c.Verdict {
	case usb.VerdictReal:
		s := ui.Good.Render("✓ 容量是真的。") + sizes
		if c.Time != "" {
			s += "（測試花了 " + c.Time + "）"
		}
		return s
	case usb.VerdictFake:
		s := ui.Bad.Render("✗ 假容量碟！") + sizes + "\n\n" +
			"寫超過實際容量的資料會壞掉，而且不會有任何錯誤訊息。不要用它存重要的東西。"
		if c.Fix != "" {
			s += "\n還是要用的話，可以把分割區縮到真實大小（之後要重新格式化）：\n  sudo " + c.Fix
		}
		return s
	case usb.VerdictDamaged:
		return ui.Bad.Render("✗ 這支碟存不住資料（f3probe 判定為損壞）。") + sizes + "\n請不要再使用。"
	}
	if err != nil {
		return ui.Bad.Render("✗ 測試沒有完成：" + err.Error())
	}
	return ui.Warning.Render("測試結束，但看不懂 f3probe 的輸出，請看上方的紀錄。")
}

// ioLine shows a running step's disk activity, for programs that report
// no progress of their own.
func ioLine(w ioWatch, start time.Time) string {
	el := "已經過 " + duration(time.Since(start))
	if !w.ok {
		return ui.Faint.Render(el)
	}
	rd, wr := w.last[0]-w.base[0], w.last[1]-w.base[1]
	act := fmt.Sprintf("讀 %s（%s/s）· 寫 %s（%s/s）",
		usb.HumanSize(rd), usb.HumanSize(int64(w.rate[0])), usb.HumanSize(wr), usb.HumanSize(int64(w.rate[1])))
	note := "這個程式不回報百分比；數字有在動就是還在跑"
	if w.rate[0] == 0 && w.rate[1] == 0 && time.Since(start) > 5*time.Second {
		note = "這幾秒沒有讀寫：可能在計算或等碟子回應，慢的碟會這樣"
	}
	return el + " · " + act + "\n   " + ui.Faint.Render(note)
}

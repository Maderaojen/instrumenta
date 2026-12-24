package usb

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Maderaojen/instrumenta/internal/sys"
	"github.com/Maderaojen/specula/deps"
)

// User is who the drive is mounted for and formatted for.
type User struct {
	Name string
	UID  int
	GID  int
}

// CurrentUser describes the user running the tool.
func CurrentUser() User {
	name := os.Getenv("USER")
	if name == "" {
		name = fmt.Sprint(os.Getuid())
	}
	return User{Name: name, UID: os.Getuid(), GID: os.Getgid()}
}

// ErrDead is returned for a drive that exposes no storage.
var ErrDead = errors.New("系統讀不到這支碟的儲存空間（容量 0，Medium not present）。" +
	"軟體無法讀寫它，也就無法清除；若裡面有敏感資料，請拆開外殼、物理破壞快閃記憶體晶片")

// ErrOffline is returned for a drive the kernel has taken offline.
var ErrOffline = errors.New("系統已停用這支碟（讀取錯誤太多，錯誤處理失敗後被設成離線），所有讀寫都會被拒絕。" +
	"請先卸載，再拔掉重插；重插後若很快又出錯，這支碟就不適合再用了")

// ErrReadOnly is returned when writing to a write-protected drive.
var ErrReadOnly = errors.New("這支碟回報「防寫」，系統只能讀、不能寫，所以無法格式化、改名或寫入映像。" +
	"先看側邊有沒有防寫開關，切掉後重插；沒有開關的話，通常是主控晶片偵測到快閃記憶體老化，把自己鎖成唯讀，軟體解不開")

// writable refuses drives that cannot be written.
func writable(d Disk) error {
	if err := usable(d); err != nil {
		return err
	}
	if d.ReadOnly {
		return ErrReadOnly
	}
	return nil
}

// usable refuses dead and offline drives.
func usable(d Disk) error {
	if d.Dead() {
		return ErrDead
	}
	if d.Offline() {
		return ErrOffline
	}
	return nil
}

// MediaRoot is the parent of the mount points this tool creates.
var MediaRoot = "/media"

// MountTarget picks the directory a filesystem is mounted on:
// /media/<user>/<label>, or the partition name when there is no label or the
// label's directory is taken by another mount.
func MountTarget(p Partition, u User, taken func(string) bool) string {
	base := filepath.Join(MediaRoot, u.Name)
	name := sanitize(p.Label)
	if name == "" {
		return filepath.Join(base, p.Name)
	}
	t := filepath.Join(base, name)
	if taken != nil && taken(t) {
		return filepath.Join(base, name+"-"+p.Name)
	}
	return t
}

func sanitize(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r == '/' || r == 0 || r < 32 {
			return '_'
		}
		return r
	}, s)
	if s == "." || s == ".." {
		return ""
	}
	return s
}

// MountOptions returns mount -o options for a filesystem type. FAT, exFAT
// and NTFS have no owners, so the files are given to the user; UTF-8 keeps
// Chinese file names readable. ISO images are read only.
func MountOptions(fstype string, u User) string {
	switch fstype {
	case "vfat", "msdos":
		return fmt.Sprintf("uid=%d,gid=%d,iocharset=utf8,shortname=mixed,umask=022", u.UID, u.GID)
	case "exfat":
		return fmt.Sprintf("uid=%d,gid=%d,iocharset=utf8,umask=022", u.UID, u.GID)
	case "ntfs", "ntfs3":
		return fmt.Sprintf("uid=%d,gid=%d,umask=022", u.UID, u.GID)
	case "iso9660", "udf":
		return "ro"
	}
	return ""
}

// MountPlan mounts one filesystem.
func MountPlan(p Partition, target string, u User) []sys.Step {
	args := []string{"mount"}
	if o := MountOptions(p.FSType, u); o != "" {
		args = append(args, "-o", o)
	}
	args = append(args, p.Path, target)
	return []sys.Step{
		{Desc: "建立掛載點 " + target, Args: []string{"mkdir", "-p", target}, Sudo: true},
		{Desc: "掛載 " + p.Path, Args: args, Sudo: true},
	}
}

// UnmountPlan unmounts every filesystem of the drive and removes the empty
// mount points this tool made under MediaRoot.
func UnmountPlan(d Disk) []sys.Step {
	var steps []sys.Step
	for _, p := range d.Parts {
		for _, m := range p.Mounts {
			steps = append(steps, sys.Step{Desc: "卸載 " + m, Args: []string{"umount", m}, Sudo: true})
			if strings.HasPrefix(m, MediaRoot+"/") {
				steps = append(steps, sys.Step{Desc: "移除空的掛載點 " + m, Args: []string{"rmdir", m}, Sudo: true, Optional: true})
			}
		}
	}
	return steps
}

// Filesystem is a format choice.
type Filesystem struct {
	ID       string // exfat, fat32, ntfs, ext4
	Name     string
	Note     string
	MBRType  string // sfdisk partition type
	Mkfs     string // program
	Package  string // Debian/Ubuntu package that provides Mkfs
	MaxLabel int    // in characters
}

// Filesystems are offered in this order; the first is the default.
var Filesystems = []Filesystem{
	{ID: "exfat", Name: "exFAT", Note: "Mac／Windows／Linux 都能讀寫，單檔沒有 4GB 限制（建議）", MBRType: "7", Mkfs: "mkfs.exfat", Package: "exfatprogs", MaxLabel: 11},
	{ID: "fat32", Name: "FAT32", Note: "最舊的裝置也認得（車用音響、電視），單檔最大 4GB", MBRType: "c", Mkfs: "mkfs.vfat", Package: "dosfstools", MaxLabel: 11},
	{ID: "ntfs", Name: "NTFS", Note: "Windows 原生；Mac 預設只能讀", MBRType: "7", Mkfs: "mkfs.ntfs", Package: "ntfs-3g", MaxLabel: 32},
	{ID: "ext4", Name: "ext4", Note: "只給 Linux 用；Mac／Windows 讀不到", MBRType: "83", Mkfs: "mkfs.ext4", Package: "e2fsprogs", MaxLabel: 16},
}

// FilesystemByID finds a format choice.
func FilesystemByID(id string) (Filesystem, bool) {
	for _, f := range Filesystems {
		if f.ID == id {
			return f, true
		}
	}
	return Filesystem{}, false
}

// CheckLabel validates a volume label for a filesystem.
func CheckLabel(fs Filesystem, label string) error {
	n := utf8.RuneCountInString(label)
	if n > fs.MaxLabel {
		return fmt.Errorf("%s 的名稱最多 %d 個字，現在是 %d 個", fs.Name, fs.MaxLabel, n)
	}
	if fs.ID == "fat32" {
		for _, r := range label {
			if r > 127 || strings.ContainsRune(`"*/:<>?\|+,.;=[]`, r) {
				return fmt.Errorf("FAT32 的名稱只能用英文、數字和少數符號，不能有「%c」", r)
			}
		}
	}
	return nil
}

// PartPath is the first partition's device path: /dev/sdc → /dev/sdc1,
// /dev/mmcblk0 → /dev/mmcblk0p1.
func PartPath(disk string) string {
	if disk != "" && disk[len(disk)-1] >= '0' && disk[len(disk)-1] <= '9' {
		return disk + "p1"
	}
	return disk + "1"
}

// FormatOptions are what the user chose on the format screen.
type FormatOptions struct {
	FS    Filesystem
	Label string
	Zero  bool // write zeros over the whole drive first
}

// FormatPlan erases the drive and leaves one partition with a new
// filesystem. It works on drives with no readable filesystem or partition
// table too; only a dead drive is refused.
func FormatPlan(d Disk, o FormatOptions, u User) ([]sys.Step, error) {
	if err := writable(d); err != nil {
		return nil, err
	}
	if err := CheckLabel(o.FS, o.Label); err != nil {
		return nil, err
	}
	steps := UnmountPlan(d)
	for i := len(d.Parts) - 1; i >= 0; i-- {
		if d.Parts[i].Path != d.Path {
			steps = append(steps, sys.Step{Desc: "清除 " + d.Parts[i].Path + " 的檔案系統標記", Args: []string{"wipefs", "-a", d.Parts[i].Path}, Sudo: true, Optional: true})
		}
	}
	steps = append(steps, sys.Step{Desc: "清除分割表與檔案系統標記", Args: []string{"wipefs", "-a", d.Path}, Sudo: true})
	if o.Zero {
		steps = append(steps, sys.Step{
			Desc: "整支寫零（確實抹除舊資料）",
			// Exactly the drive's size, so reaching the end is not an error
			// and a real write error stops the plan.
			Args:     []string{"dd", "if=/dev/zero", "of=" + d.Path, "bs=4M", fmt.Sprintf("count=%d", d.Size), "iflag=count_bytes", "oflag=direct", "conv=fsync", "status=progress"},
			Sudo:     true,
			Progress: d.Size,
		})
	}
	part := PartPath(d.Path)
	steps = append(steps,
		sys.Step{Desc: "建立 MBR 分割表與一個佔滿整支碟的分割區", Args: []string{"sfdisk", "--wipe", "always", "--wipe-partitions", "always", d.Path}, Stdin: "label: dos\ntype=" + o.FS.MBRType + "\n", Sudo: true},
		sys.Step{Desc: "等待系統認出新分割區", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
		sys.Step{Desc: "清除新分割區上殘留的標記", Args: []string{"wipefs", "-a", part}, Sudo: true, Optional: true},
	)
	steps = append(steps,
		sys.Step{Desc: "格式化成 " + o.FS.Name, Args: mkfsArgs(o, part, u), Sudo: true},
		// udev does not always notice a new filesystem on its own, and lsblk
		// (so this tool, and the desktop) reads udev's records.
		sys.Step{Desc: "通知系統重新讀取分割區", Args: []string{"udevadm", "trigger", "--action=change", part}, Sudo: true, Optional: true},
		sys.Step{Desc: "等待系統更新", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
		// Read the partition itself, not udev's cache, to prove it worked.
		sys.Step{Desc: "確認新檔案系統", Args: []string{"blkid", "-p", "-o", "value", "-s", "TYPE", part}, Sudo: true, Expect: fsType(o.FS.ID)},
	)
	return steps, nil
}

// fsType is what blkid reports for a format choice.
func fsType(id string) string {
	switch id {
	case "fat32":
		return "vfat"
	}
	return id
}

func mkfsArgs(o FormatOptions, part string, u User) []string {
	switch o.FS.ID {
	case "exfat":
		a := []string{"mkfs.exfat"}
		if o.Label != "" {
			a = append(a, "-L", o.Label)
		}
		return append(a, part)
	case "fat32":
		a := []string{"mkfs.vfat", "-F", "32"}
		if o.Label != "" {
			a = append(a, "-n", strings.ToUpper(o.Label))
		}
		return append(a, part)
	case "ntfs":
		a := []string{"mkfs.ntfs", "-f"}
		if o.Label != "" {
			a = append(a, "-L", o.Label)
		}
		return append(a, part)
	default: // ext4: hand the new filesystem's root to the user
		a := []string{"mkfs.ext4", "-F", "-E", fmt.Sprintf("root_owner=%d:%d", u.UID, u.GID)}
		if o.Label != "" {
			a = append(a, "-L", o.Label)
		}
		return append(a, part)
	}
}

// LabelPlan renames a filesystem; it is unmounted first.
func LabelPlan(p Partition, label string) ([]sys.Step, error) {
	var args []string
	switch p.FSType {
	case "exfat":
		args = []string{"exfatlabel", p.Path, label}
	case "vfat":
		if err := CheckLabel(Filesystems[1], label); err != nil {
			return nil, err
		}
		args = []string{"fatlabel", p.Path, strings.ToUpper(label)}
	case "ntfs":
		args = []string{"ntfslabel", p.Path, label}
	case "ext2", "ext3", "ext4":
		args = []string{"e2label", p.Path, label}
	default:
		return nil, fmt.Errorf("不支援幫 %s 改名", p.FSType)
	}
	if fs, ok := FilesystemByID(map[string]string{"exfat": "exfat", "ntfs": "ntfs", "ext2": "ext4", "ext3": "ext4", "ext4": "ext4"}[p.FSType]); ok {
		if err := CheckLabel(fs, label); err != nil {
			return nil, err
		}
	}
	var steps []sys.Step
	for _, m := range p.Mounts {
		steps = append(steps, sys.Step{Desc: "卸載 " + m, Args: []string{"umount", m}, Sudo: true})
	}
	return append(steps,
		sys.Step{Desc: "改名為「" + label + "」", Args: args, Sudo: true},
		sys.Step{Desc: "通知系統重新讀取分割區", Args: []string{"udevadm", "trigger", "--action=change", p.Path}, Sudo: true, Optional: true},
		sys.Step{Desc: "等待系統更新", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
	), nil
}

// LabelTool is the program LabelPlan needs for a filesystem type.
func LabelTool(fstype string) (prog, pkg string) {
	switch fstype {
	case "exfat":
		return "exfatlabel", "exfatprogs"
	case "vfat":
		return "fatlabel", "dosfstools"
	case "ntfs":
		return "ntfslabel", "ntfs-3g"
	case "ext2", "ext3", "ext4":
		return "e2label", "e2fsprogs"
	}
	return "", ""
}

// ReadTestPlan reads the whole drive once. dd stops at the first unreadable
// block, so a failure points at a bad area.
func ReadTestPlan(d Disk) ([]sys.Step, error) {
	if err := usable(d); err != nil {
		return nil, err
	}
	return []sys.Step{{
		Desc:     "從頭到尾讀一遍整支碟",
		Args:     []string{"dd", "if=" + d.Path, "of=/dev/null", "bs=4M", "iflag=direct", "status=progress"},
		Sudo:     true,
		Progress: d.Size,
	}}, nil
}

// WriteImagePlan writes an ISO or disk image to the drive, e.g. to make a
// boot drive.
func WriteImagePlan(d Disk, image string) ([]sys.Step, error) {
	if err := writable(d); err != nil {
		return nil, err
	}
	fi, err := os.Stat(image)
	if err != nil {
		return nil, fmt.Errorf("讀不到映像檔：%w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是一般檔案", image)
	}
	if fi.Size() > d.Size {
		return nil, fmt.Errorf("映像檔 %s 比隨身碟 %s 大", HumanSize(fi.Size()), HumanSize(d.Size))
	}
	steps := UnmountPlan(d)
	steps = append(steps,
		sys.Step{Desc: "寫入映像檔", Args: []string{"dd", "if=" + image, "of=" + d.Path, "bs=4M", "oflag=direct", "conv=fsync", "status=progress"}, Sudo: true, Progress: fi.Size()},
		sys.Step{Desc: "等待系統認出新分割區", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
	)
	return steps, nil
}

// ProbePlan makes udev read the drive again. lsblk shows udev's records,
// which can lag behind a new filesystem or label written by another tool.
func ProbePlan(d Disk) []sys.Step {
	return []sys.Step{
		{Desc: "請系統重新讀取 " + d.Path, Args: []string{"udevadm", "trigger", "--action=change", "--sysname-match=" + d.Name + "*"}, Sudo: true},
		{Desc: "等待系統更新", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
	}
}

// EjectPlan unmounts the drive and powers it off so it can be pulled out.
func EjectPlan(d Disk) []sys.Step {
	steps := UnmountPlan(d)
	return append(steps, sys.Step{Desc: "切斷電源，可以安全拔除", Args: []string{"udisksctl", "power-off", "--no-user-interaction", "-b", d.Path}, Sudo: true})
}

// Required lists the programs a plan uses that are missing, each with the
// package that provides it.
func Required(steps []sys.Step) map[string]string {
	pkgs := map[string]string{
		"mkfs.exfat": "exfatprogs", "exfatlabel": "exfatprogs",
		"mkfs.vfat": "dosfstools", "fatlabel": "dosfstools",
		"mkfs.ntfs": "ntfs-3g", "ntfslabel": "ntfs-3g",
		"mkfs.ext4": "e2fsprogs", "e2label": "e2fsprogs",
		"wipefs": "util-linux", "sfdisk": "fdisk", "udisksctl": "udisks2",
		"f3probe":       "f3",
		"wimlib-imagex": "wimtools", "rsync": "rsync",
	}
	missing := map[string]string{}
	for _, s := range steps {
		if !deps.Have(s.Args[0]) {
			missing[s.Args[0]] = pkgs[s.Args[0]]
		}
	}
	return missing
}

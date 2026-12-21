// Package usb finds USB drives and builds the plans that mount, check,
// wipe and format them.
package usb

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

// Partition is a filesystem the user can mount: a partition, or the whole
// disk when it carries a filesystem without a partition table.
type Partition struct {
	Name    string
	Path    string
	Size    int64
	FSType  string
	Label   string
	Mounts  []string
	FSUsed  int64
	FSAvail int64
	Usage   bool // FSUsed/FSAvail are known (only while mounted)
}

// Mounted reports whether the filesystem is mounted anywhere.
func (p Partition) Mounted() bool { return len(p.Mounts) > 0 }

// MountPoint is the first mount point, or "".
func (p Partition) MountPoint() string {
	if len(p.Mounts) == 0 {
		return ""
	}
	return p.Mounts[0]
}

// Disk is one USB drive.
type Disk struct {
	Name       string
	Path       string
	Model      string
	Vendor     string
	Size       int64
	PTType     string
	FSType     string // a filesystem on the whole disk (superfloppy or hybrid ISO)
	Label      string
	Parts      []Partition // the disk's partitions as lsblk lists them
	Port       string      // USB port, e.g. "4-2.3"
	SpeedMbps  int         // negotiated link speed; 0 when unknown
	USBVersion string      // the device's USB version (bcdUSB), e.g. "3.20"
	Product    string      // the USB product string, e.g. "Ultra USB 3.0"
	State      string      // SCSI device state from sysfs: "running", "offline", …; "" unknown
	ReadOnly   bool        // the drive reports write protect (switch, or a controller locked after wear)
	IOErrors   int         // kernel I/O errors since the drive was attached; -1 unknown
	Resets     int         // USB link resets since the drive was attached
}

// Dead reports a drive that answers on USB but exposes no storage, the
// "Medium not present" failure: nothing can be read or written.
func (d Disk) Dead() bool { return d.Size == 0 }

// usb3Name matches product names that promise USB 3.
var usb3Name = regexp.MustCompile(`(?i)usb ?3|3\.[012] ?gen|\b3\.[012]\b`)

// Offline reports a drive the kernel gave up on after failed error
// recovery ("Device offlined"). Every read and write is refused until the
// drive is unplugged and plugged in again.
func (d Disk) Offline() bool { return d.State != "" && d.State != "running" }

// SlowLink reports a USB 3 drive running at USB 2 speed. A USB 3 drive
// attached at USB 2 also reports USB 2.10 as its version, so the product
// name is the only other hint.
func (d Disk) SlowLink() bool {
	if d.SpeedMbps <= 0 || d.SpeedMbps >= 5000 {
		return false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(d.USBVersion), 64)
	if err == nil && v >= 3 {
		return true
	}
	return usb3Name.MatchString(d.Product + " " + d.Model)
}

// Mountable lists the filesystems that can be mounted.
func (d Disk) Mountable() []Partition {
	var out []Partition
	for _, p := range d.Parts {
		if p.FSType != "" && p.FSType != "swap" {
			out = append(out, p)
		}
	}
	if len(out) == 0 && d.FSType != "" && len(d.Parts) == 0 {
		out = append(out, Partition{Name: d.Name, Path: d.Path, Size: d.Size, FSType: d.FSType, Label: d.Label})
	}
	return out
}

// Mounted lists every mount point that belongs to the drive.
func (d Disk) MountPoints() []string {
	var out []string
	for _, p := range d.Parts {
		out = append(out, p.Mounts...)
	}
	return out
}

// Used sums the used space over mounted filesystems; ok is false when no
// filesystem is mounted, since lsblk only knows usage for mounted ones.
func (d Disk) Used() (used, size int64, ok bool) {
	for _, p := range d.Mountable() {
		if p.Usage {
			used += p.FSUsed
			size += p.FSUsed + p.FSAvail
			ok = true
		}
	}
	return
}

// DisplayName is the label if there is one, else the model.
func (d Disk) DisplayName() string {
	for _, p := range d.Parts {
		if p.Label != "" {
			return p.Label
		}
	}
	if d.Label != "" {
		return d.Label
	}
	return strings.TrimSpace(d.Model)
}

// --- lsblk -------------------------------------------------------------------

// LsblkArgs are the arguments Scan gives lsblk.
var LsblkArgs = []string{"-J", "-b", "-o", "NAME,PATH,SIZE,TYPE,FSTYPE,LABEL,MODEL,VENDOR,TRAN,RM,HOTPLUG,MOUNTPOINTS,FSUSED,FSAVAIL,PTTYPE"}

type lsblkOut struct {
	Blockdevices []lsblkDev `json:"blockdevices"`
}

type lsblkDev struct {
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Size        flexInt    `json:"size"`
	Type        string     `json:"type"`
	FSType      *string    `json:"fstype"`
	Label       *string    `json:"label"`
	Model       *string    `json:"model"`
	Vendor      *string    `json:"vendor"`
	Tran        *string    `json:"tran"`
	Mountpoints []*string  `json:"mountpoints"`
	FSUsed      *flexInt   `json:"fsused"`
	FSAvail     *flexInt   `json:"fsavail"`
	PTType      *string    `json:"pttype"`
	Children    []lsblkDev `json:"children"`
}

// flexInt accepts numbers, numeric strings and null: lsblk versions differ.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "null" || s == "" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*f = flexInt(n)
	return nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// systemMounts mark a drive that holds the running system. Such a drive is
// never offered, even when it is attached over USB.
var systemMounts = map[string]bool{"/": true, "/boot": true, "/boot/efi": true, "/usr": true, "/var": true, "/home": true, "[SWAP]": true}

// Parse turns lsblk JSON into the USB drives it lists. Drives that hold a
// system mount, or anything below them (LVM, crypt), are left out.
func Parse(data []byte) ([]Disk, error) {
	var out lsblkOut
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("lsblk 輸出無法解析：%w", err)
	}
	var disks []Disk
	for _, d := range out.Blockdevices {
		if d.Type != "disk" || str(d.Tran) != "usb" {
			continue
		}
		if holdsSystem(d) {
			continue
		}
		disk := Disk{
			Name:   d.Name,
			Path:   d.Path,
			Model:  str(d.Model),
			Vendor: str(d.Vendor),
			Size:   int64(d.Size),
			PTType: str(d.PTType),
			FSType: str(d.FSType),
			Label:  str(d.Label),
		}
		if disk.Path == "" {
			disk.Path = "/dev/" + d.Name
		}
		for _, c := range d.Children {
			if c.Type != "part" {
				continue
			}
			p := Partition{
				Name:   c.Name,
				Path:   c.Path,
				Size:   int64(c.Size),
				FSType: str(c.FSType),
				Label:  str(c.Label),
			}
			if p.Path == "" {
				p.Path = "/dev/" + c.Name
			}
			for _, m := range c.Mountpoints {
				if m != nil && *m != "" {
					p.Mounts = append(p.Mounts, *m)
				}
			}
			if c.FSUsed != nil && c.FSAvail != nil && len(p.Mounts) > 0 {
				p.FSUsed, p.FSAvail, p.Usage = int64(*c.FSUsed), int64(*c.FSAvail), true
			}
			disk.Parts = append(disk.Parts, p)
		}
		// A filesystem on the whole disk, mounted directly.
		if len(disk.Parts) == 0 {
			var mounts []string
			for _, m := range d.Mountpoints {
				if m != nil && *m != "" {
					mounts = append(mounts, *m)
				}
			}
			if disk.FSType != "" {
				p := Partition{Name: d.Name, Path: disk.Path, Size: disk.Size, FSType: disk.FSType, Label: disk.Label, Mounts: mounts}
				if d.FSUsed != nil && d.FSAvail != nil && len(mounts) > 0 {
					p.FSUsed, p.FSAvail, p.Usage = int64(*d.FSUsed), int64(*d.FSAvail), true
				}
				disk.Parts = []Partition{p}
			}
		}
		disks = append(disks, disk)
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })
	return disks, nil
}

func holdsSystem(d lsblkDev) bool {
	for _, m := range d.Mountpoints {
		if m != nil && systemMounts[*m] {
			return true
		}
	}
	for _, c := range d.Children {
		if holdsSystem(c) {
			return true
		}
	}
	return false
}

// --- sysfs -------------------------------------------------------------------

// SysRoot is where sysfs is read; tests point it elsewhere.
var SysRoot = "/sys"

// linkInfo walks up from the block device to the USB device that carries it
// and reads its port, the negotiated speed and the USB version.
func linkInfo(name string) (port string, speed int, version, product string) {
	dev, err := filepath.EvalSymlinks(filepath.Join(SysRoot, "block", name, "device"))
	if err != nil {
		return "", 0, "", ""
	}
	for dir := dev; dir != "/" && dir != "." && strings.HasPrefix(dir, SysRoot); dir = filepath.Dir(dir) {
		sp, err1 := os.ReadFile(filepath.Join(dir, "speed"))
		ver, err2 := os.ReadFile(filepath.Join(dir, "version"))
		if err1 == nil && err2 == nil {
			n, _ := strconv.Atoi(strings.TrimSpace(string(sp)))
			prod, _ := os.ReadFile(filepath.Join(dir, "product"))
			return filepath.Base(dir), n, strings.TrimSpace(string(ver)), strings.TrimSpace(string(prod))
		}
	}
	return "", 0, "", ""
}

// --- kernel log --------------------------------------------------------------

// KernelLog returns this boot's kernel messages: journalctl first, dmesg as
// a fallback. An error means neither could be read without root.
func KernelLog() (string, error) {
	if out, err := sys.Output("journalctl", "-k", "-b", "--no-pager", "-o", "cat"); err == nil && out != "" {
		return out, nil
	}
	return sys.Output("dmesg")
}

// CountErrors counts, in a kernel log, the I/O errors of one block device and
// the resets of its USB port (e.g. "4-2.3"; "" skips resets) since the device
// was last attached. Device names are reused when drives are swapped, so only
// lines after the last "Attached SCSI" line for that name count.
func CountErrors(log, name, port string) (ioErrors, resets int) {
	lines := strings.Split(log, "\n")
	start := -1
	tag := "[" + name + "]"
	for i, l := range lines {
		if strings.Contains(l, tag) && strings.Contains(l, "Attached SCSI") {
			start = i
		}
	}
	if start < 0 {
		start = 0
	}
	ioTag := "dev " + name + ","
	for _, l := range lines[start:] {
		if strings.Contains(l, "I/O error, "+ioTag) {
			ioErrors++
		}
		if port != "" && strings.HasPrefix(l, "usb "+port+":") && strings.Contains(l, "reset ") {
			resets++
		}
	}
	return
}

// --- scan --------------------------------------------------------------------

// Scan lists the USB drives with link speed and error counts filled in.
func Scan() ([]Disk, error) {
	out, err := sys.Output("lsblk", LsblkArgs...)
	if err != nil {
		return nil, err
	}
	disks, err := Parse([]byte(out))
	if err != nil {
		return nil, err
	}
	log, logErr := KernelLog()
	for i := range disks {
		disks[i].Port, disks[i].SpeedMbps, disks[i].USBVersion, disks[i].Product = linkInfo(disks[i].Name)
		if st, err := os.ReadFile(filepath.Join(SysRoot, "block", disks[i].Name, "device", "state")); err == nil {
			disks[i].State = strings.TrimSpace(string(st))
		}
		if ro, err := os.ReadFile(filepath.Join(SysRoot, "block", disks[i].Name, "ro")); err == nil {
			disks[i].ReadOnly = strings.TrimSpace(string(ro)) == "1"
		}
		if logErr != nil {
			disks[i].IOErrors = -1
			continue
		}
		disks[i].IOErrors, disks[i].Resets = CountErrors(log, disks[i].Name, disks[i].Port)
	}
	return disks, nil
}

// --- formatting helpers --------------------------------------------------------

// HumanSize formats bytes the way lsblk does: 1024-based, one decimal.
func HumanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	units := "KMGTPE"
	f := float64(n)
	i := -1
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if f >= 100 {
		return fmt.Sprintf("%.0f%c", f, units[i])
	}
	return fmt.Sprintf("%.1f%c", f, units[i])
}

// SpeedText describes a link speed.
func SpeedText(mbps int) string {
	switch {
	case mbps <= 0:
		return "—"
	case mbps >= 1000:
		return fmt.Sprintf("%gG", float64(mbps)/1000)
	default:
		return fmt.Sprintf("%dM", mbps)
	}
}

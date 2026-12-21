package usb

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

func load(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lsblk-sample.json is a home server: an NVMe system disk with LVM and
// three USB drives, two of them hybrid Ubuntu ISOs, one FAT32 data drive.
func TestParseSample(t *testing.T) {
	disks, err := Parse(load(t, "lsblk-sample.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range disks {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, ","); got != "sda,sdb,sdc" {
		t.Fatalf("drives = %s, want sda,sdb,sdc (no nvme, no loop)", got)
	}
	sdc := disks[2]
	if sdc.Model != "Ultra USB 3.0" || sdc.Size != 61505273856 {
		t.Errorf("sdc = %q %d", sdc.Model, sdc.Size)
	}
	if len(sdc.Parts) != 1 || sdc.Parts[0].FSType != "vfat" || sdc.Parts[0].Label != "DATA" {
		t.Fatalf("sdc parts = %+v", sdc.Parts)
	}
	p := sdc.Parts[0]
	if !p.Mounted() || p.MountPoint() != "/mnt/usb" || !p.Usage || p.FSUsed == 0 {
		t.Errorf("sdc1 mount/usage = %+v", p)
	}
	if sdc.DisplayName() != "DATA" {
		t.Errorf("DisplayName = %q", sdc.DisplayName())
	}
	// The hybrid ISO: four partitions, two of them unmountable or tiny.
	sda := disks[0]
	if len(sda.Parts) != 4 {
		t.Fatalf("sda parts = %d", len(sda.Parts))
	}
	if got := len(sda.Mountable()); got != 3 {
		t.Errorf("sda mountable = %d, want 3 (iso9660, ESP, ext4; not the empty one)", got)
	}
}

func TestParseSkipsSystemDisk(t *testing.T) {
	js := `{"blockdevices":[
	 {"name":"sdz","path":"/dev/sdz","size":1000,"type":"disk","tran":"usb","mountpoints":[null],
	  "children":[{"name":"sdz1","path":"/dev/sdz1","size":1000,"type":"part","fstype":"ext4","mountpoints":["/"]}]},
	 {"name":"sdy","path":"/dev/sdy","size":"2000","type":"disk","tran":"usb","rm":"1","mountpoints":[null],
	  "children":[{"name":"sdy1","size":"2000","type":"part","fstype":"crypto_LUKS","mountpoints":[null],
	   "children":[{"name":"root","type":"crypt","mountpoints":["/home"]}]}]}
	]}`
	disks, err := Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 0 {
		t.Fatalf("a USB drive holding / or /home was offered: %+v", disks)
	}
}

// The Imation drive: it answers on USB but its size drops to 0.
func TestDeadDrive(t *testing.T) {
	js := `{"blockdevices":[{"name":"sdb","path":"/dev/sdb","size":0,"type":"disk","tran":"usb","model":"USB DISK 30X","mountpoints":[null]}]}`
	disks, err := Parse([]byte(js))
	if err != nil || len(disks) != 1 {
		t.Fatal(err, disks)
	}
	d := disks[0]
	if !d.Dead() {
		t.Fatal("size 0 drive not dead")
	}
	if _, err := FormatPlan(d, FormatOptions{FS: Filesystems[0]}, User{}); err != ErrDead {
		t.Errorf("FormatPlan on dead drive: %v", err)
	}
	if _, err := ReadTestPlan(d); err != ErrDead {
		t.Errorf("ReadTestPlan on dead drive: %v", err)
	}
}

// the sample's Transcend after its read test: the kernel offlined it, yet lsblk
// still lists it, mounted.
func TestOfflineDrive(t *testing.T) {
	disks, _ := Parse(load(t, "lsblk-sample.json"))
	d := disks[0]
	d.State = "offline"
	if !d.Offline() || d.Dead() {
		t.Fatal("offline drive not recognised")
	}
	if _, err := ReadTestPlan(d); err != ErrOffline {
		t.Errorf("ReadTestPlan: %v", err)
	}
	if _, err := FormatPlan(d, FormatOptions{FS: Filesystems[0]}, User{}); err != ErrOffline {
		t.Errorf("FormatPlan: %v", err)
	}
	if len(UnmountPlan(d)) == 0 {
		t.Error("an offline drive must still be unmountable")
	}
	for _, st := range []string{"", "running"} {
		if (Disk{State: st}).Offline() {
			t.Errorf("state %q counted as offline", st)
		}
	}
}

// A shell left inside the drive keeps it busy; Holders must name it.
func TestHolders(t *testing.T) {
	mnt := t.TempDir()
	inner := mnt + "/logs"
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.Dir = inner
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	hs := Holders(mnt)
	found := false
	for _, h := range hs {
		if h.PID == cmd.Process.Pid {
			found = true
			if h.How != "cwd" || h.Path != inner || h.Name != "sleep" {
				t.Errorf("holder = %+v", h)
			}
		}
	}
	if !found {
		t.Fatalf("sleep in %s not found among %+v", inner, hs)
	}
	if hs := Holders(mnt + "-other"); len(hs) != 0 {
		t.Errorf("prefix match: %+v", hs)
	}
}

func TestProbePlan(t *testing.T) {
	steps := ProbePlan(Disk{Name: "sda", Path: "/dev/sda"})
	if got := strings.Join(steps[0].Args, " "); got != "udevadm trigger --action=change --sysname-match=sda*" || !steps[0].Sudo {
		t.Errorf("probe = %s", got)
	}
}

func TestSuperfloppy(t *testing.T) {
	js := `{"blockdevices":[{"name":"sdd","path":"/dev/sdd","size":8000,"type":"disk","tran":"usb","fstype":"vfat","label":"CAM","mountpoints":["/media/u/CAM"],"fsused":10,"fsavail":90}]}`
	disks, _ := Parse([]byte(js))
	m := disks[0].Mountable()
	if len(m) != 1 || m[0].Path != "/dev/sdd" || !m[0].Mounted() || !m[0].Usage {
		t.Fatalf("superfloppy mountable = %+v", m)
	}
}

// kernel-sample.log: the Transcend (sda) hit a bad area during a read test;
// sdb was first the dead Imation, then a healthy SanDisk under the same name.
func TestCountErrors(t *testing.T) {
	log := string(load(t, "kernel-sample.log"))
	if io, resets := CountErrors(log, "sda", "4-2.3"); io != 5 || resets != 9 {
		t.Errorf("sda = %d I/O errors, %d resets; want 5, 9", io, resets)
	}
	if io, _ := CountErrors(log, "sdb", "4-1"); io != 0 {
		t.Errorf("sdb = %d I/O errors; the errors belong to the earlier drive named sdb", io)
	}
	if io, _ := CountErrors(log, "sdc", "3-2.4"); io != 0 {
		t.Errorf("sdc = %d I/O errors", io)
	}
	// Cut the log right after the Imation's failure: it is the sdb then.
	cut := log[:strings.Index(log, "usb 3-2.2: USB disconnect")]
	if io, _ := CountErrors(cut, "sdb", ""); io == 0 {
		t.Error("the Imation's errors were not counted")
	}
}

func TestSlowLink(t *testing.T) {
	cases := []struct {
		ver, product string
		speed        int
		slow         bool
	}{
		{"3.00", "", 480, true},
		{"3.20", "SanDisk 3.2Gen1", 5000, false},
		{"2.00", "USB DISK 30X", 480, false}, // the Imation: a USB 2 drive
		{"", "", 480, false},
		{"3.00", "", 0, false},
		// the sample's sdc: a USB 3 drive at USB 2 reports version 2.10.
		{"2.10", "Ultra USB 3.0", 480, true},
		{"2.10", "Cruzer Blade", 480, false},
	}
	for _, c := range cases {
		if got := (Disk{USBVersion: c.ver, Product: c.product, SpeedMbps: c.speed}).SlowLink(); got != c.slow {
			t.Errorf("USB %q %q at %d: slow = %v", c.ver, c.product, c.speed, got)
		}
	}
}

func TestFormatPlanExfat(t *testing.T) {
	disks, _ := Parse(load(t, "lsblk-sample.json"))
	sdc := disks[2]
	u := User{Name: "user", UID: 1000, GID: 1000}
	steps, err := FormatPlan(sdc, FormatOptions{FS: Filesystems[0], Label: "DATA"}, u)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, s := range steps {
		if !s.Sudo {
			t.Errorf("step %q is not privileged", s.Desc)
		}
		cmds = append(cmds, strings.Join(s.Args, " "))
	}
	want := []string{
		"umount /mnt/usb",
		"wipefs -a /dev/sdc1",
		"wipefs -a /dev/sdc",
		"sfdisk --wipe always --wipe-partitions always /dev/sdc",
		"udevadm settle",
		"wipefs -a /dev/sdc1",
		"mkfs.exfat -L DATA /dev/sdc1",
		"udevadm trigger --action=change /dev/sdc1",
		"udevadm settle",
		"blkid -p -o value -s TYPE /dev/sdc1",
	}
	if strings.Join(cmds, "\n") != strings.Join(want, "\n") {
		t.Errorf("plan:\n%s\nwant:\n%s", strings.Join(cmds, "\n"), strings.Join(want, "\n"))
	}
	if last := steps[len(steps)-1]; last.Expect != "exfat" {
		t.Errorf("the plan does not check the result: %+v", last)
	}
	if steps[3].Stdin != "label: dos\ntype=7\n" {
		t.Errorf("sfdisk input = %q", steps[3].Stdin)
	}
}

func TestFormatPlanZeroAndExt4(t *testing.T) {
	d := Disk{Name: "sdx", Path: "/dev/sdx", Size: 1 << 30}
	ext4, _ := FilesystemByID("ext4")
	steps, err := FormatPlan(d, FormatOptions{FS: ext4, Label: "data", Zero: true}, User{UID: 1000, GID: 1001})
	if err != nil {
		t.Fatal(err)
	}
	var zero, mkfs *sys.Step
	for i := range steps {
		switch steps[i].Args[0] {
		case "dd":
			zero = &steps[i]
		case "mkfs.ext4":
			mkfs = &steps[i]
		}
	}
	if zero == nil || zero.Optional || zero.Progress != 1<<30 || !contains(zero.Args, "count=1073741824") || !contains(zero.Args, "iflag=count_bytes") {
		t.Errorf("zero step = %+v", zero)
	}
	if mkfs == nil || !contains(mkfs.Args, "root_owner=1000:1001") {
		t.Errorf("mkfs step = %+v", mkfs)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func TestCheckLabel(t *testing.T) {
	exfat, fat, ext4 := Filesystems[0], Filesystems[1], Filesystems[3]
	ok := []struct {
		fs    Filesystem
		label string
	}{{exfat, "DATA"}, {exfat, "隨身碟"}, {exfat, "ABCDEFGHIJK"}, {fat, "MY_USB"}, {ext4, "backup-2026"}}
	for _, c := range ok {
		if err := CheckLabel(c.fs, c.label); err != nil {
			t.Errorf("%s %q: %v", c.fs.Name, c.label, err)
		}
	}
	bad := []struct {
		fs    Filesystem
		label string
	}{{exfat, "ABCDEFGHIJKL"}, {fat, "隨身碟"}, {fat, "A.B"}, {ext4, "seventeen-chars-x"}}
	for _, c := range bad {
		if err := CheckLabel(c.fs, c.label); err == nil {
			t.Errorf("%s %q accepted", c.fs.Name, c.label)
		}
	}
}

func TestPartPath(t *testing.T) {
	for in, want := range map[string]string{"/dev/sdc": "/dev/sdc1", "/dev/mmcblk0": "/dev/mmcblk0p1", "/dev/nvme1n1": "/dev/nvme1n1p1"} {
		if got := PartPath(in); got != want {
			t.Errorf("PartPath(%s) = %s", in, got)
		}
	}
}

func TestMountTarget(t *testing.T) {
	u := User{Name: "user", UID: 1000, GID: 1000}
	p := Partition{Name: "sdc1", Label: "DATA"}
	if got := MountTarget(p, u, nil); got != "/media/user/DATA" {
		t.Errorf("got %s", got)
	}
	taken := func(s string) bool { return s == "/media/user/DATA" }
	if got := MountTarget(p, u, taken); got != "/media/user/DATA-sdc1" {
		t.Errorf("taken: got %s", got)
	}
	if got := MountTarget(Partition{Name: "sdb4", Label: "../x"}, u, nil); got != "/media/user/.._x" {
		t.Errorf("slash in label: got %s", got)
	}
	if got := MountTarget(Partition{Name: "sdb4", Label: ".."}, u, nil); got != "/media/user/sdb4" {
		t.Errorf("dot-dot label: got %s", got)
	}
}

func TestMountOptions(t *testing.T) {
	u := User{UID: 1000, GID: 1000}
	if o := MountOptions("vfat", u); !strings.Contains(o, "iocharset=utf8") || !strings.Contains(o, "uid=1000") {
		t.Errorf("vfat: %s", o)
	}
	if o := MountOptions("ext4", u); o != "" {
		t.Errorf("ext4 has owners; no uid option: %s", o)
	}
	if o := MountOptions("iso9660", u); o != "ro" {
		t.Errorf("iso: %s", o)
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0B", 1536: "1.5K", 61505273856: "57.3G", 15804137472: "14.7G", 1 << 40: "1.0T"} {
		if got := HumanSize(n); got != want {
			t.Errorf("HumanSize(%d) = %s, want %s", n, got, want)
		}
	}
}

func TestReadOnlyRefusesWrites(t *testing.T) {
	d := Disk{Name: "sda", Path: "/dev/sda", Size: 4 << 30, ReadOnly: true}
	if _, err := FormatPlan(d, FormatOptions{FS: Filesystems[1], Label: "DEIMOS"}, User{Name: "user", UID: 1000, GID: 1000}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("format: %v", err)
	}
	if _, err := WriteImagePlan(d, "/nonexistent.iso"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("image: %v", err)
	}
	// Reading still works: backup and the read test stay available.
	if _, err := ReadTestPlan(d); err != nil {
		t.Errorf("read test refused: %v", err)
	}
}

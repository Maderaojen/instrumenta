package usb

import (
	"errors"
	"strings"
	"testing"

	"github.com/Maderaojen/instrumenta/internal/winiso"
)

func win11(size int64) winiso.Info {
	return winiso.Info{Image: "sources/install.wim", ImageSize: size, Total: size + 950<<20, Files: 1065, Arch: "amd64", Build: 26300, SPBuild: 9457}
}

func stick() Disk {
	return Disk{Name: "sda", Path: "/dev/sda", Size: 28 << 30,
		Parts: []Partition{{Name: "sda1", Path: "/dev/sda1", FSType: "exfat", Label: "CALLISTO", Mounts: []string{"/media/user/CALLISTO"}}}}
}

func commands(t *testing.T, o WindowsOptions) []string {
	t.Helper()
	steps, err := WindowsPlan(stick(), o)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range steps {
		out = append(out, s.String())
	}
	return out
}

func TestWindowsPlanSplit(t *testing.T) {
	iso := "/home/user/Downloads/Win11.iso"
	o := WindowsOptions{ISO: iso, Info: win11(8050474966), Unattend: true, Work: "/run/instrumenta/w1"}
	got := strings.Join(commands(t, o), "\n")
	want := []string{
		"sudo umount /media/user/CALLISTO",
		"sudo wipefs -a /dev/sda1",
		"sudo wipefs -a /dev/sda",
		`printf "label: gpt\ntype=EBD0A0A2-B9E5-4433-87C0-68B6B72699C7, name=\"WIN11\"\n" | sudo sfdisk --wipe always --wipe-partitions always /dev/sda`,
		"sudo mkfs.vfat -F 32 -n WIN11 /dev/sda1",
		"sudo mkdir -p /run/instrumenta/w1/iso /run/instrumenta/w1/usb",
		"sudo mount -t udf -o ro,loop " + iso + " /run/instrumenta/w1/iso",
		"sudo mount -t vfat -o utf8 /dev/sda1 /run/instrumenta/w1/usb",
		"sudo rsync -r --info=progress2 --no-inc-recursive --exclude=/sources/install.wim /run/instrumenta/w1/iso/ /run/instrumenta/w1/usb/",
		"sudo wimlib-imagex split /run/instrumenta/w1/iso/sources/install.wim /run/instrumenta/w1/usb/sources/install.swm 3800",
		"sudo dd of=/run/instrumenta/w1/usb/autounattend.xml conv=fsync status=none < autounattend.xml",
		"sudo sync -f /run/instrumenta/w1/usb",
		"sudo umount /run/instrumenta/w1/usb",
		"sudo umount /run/instrumenta/w1/iso",
		"sudo blkid -p -o value -s TYPE /dev/sda1",
	}
	last := -1
	for _, w := range want {
		i := strings.Index(got, w)
		if i < 0 {
			t.Errorf("missing: %s", w)
			continue
		}
		if i < last {
			t.Errorf("out of order: %s", w)
		}
		last = i
	}
	if t.Failed() {
		t.Log("\n" + got)
	}
	steps, _ := WindowsPlan(stick(), o)
	for _, s := range steps {
		switch s.Args[0] {
		case "rsync":
			if s.Progress != 950<<20 {
				t.Errorf("rsync progress total %d", s.Progress)
			}
		case "wimlib-imagex":
			if s.Progress != 8050474966 {
				t.Errorf("split progress total %d", s.Progress)
			}
		case "dd":
			if !strings.Contains(s.Stdin, "BypassTPMCheck") {
				t.Error("autounattend.xml content not fed")
			}
		case "blkid":
			if s.Expect != "vfat" {
				t.Error("no check of the new filesystem")
			}
		}
	}
}

func TestWindowsPlanSmallWIM(t *testing.T) {
	o := WindowsOptions{ISO: "/x.iso", Info: win11(3 << 30)}
	got := strings.Join(commands(t, o), "\n")
	if strings.Contains(got, "wimlib") || strings.Contains(got, "--exclude") {
		t.Errorf("a wim under 4 GiB is copied as-is:\n%s", got)
	}
	if strings.Contains(got, "autounattend") {
		t.Error("autounattend.xml written though turned off")
	}
	if !strings.Contains(got, "/run/instrumenta/win/iso") {
		t.Error("default work dir not used")
	}
}

func TestWindowsPlanRefuses(t *testing.T) {
	cases := map[string]struct {
		d    Disk
		info winiso.Info
		want string
	}{
		"too small":   {Disk{Name: "sda", Path: "/dev/sda", Size: 8 << 30}, win11(8 << 30), "放不下"},
		"big ESD":     {stick(), winiso.Info{Image: "sources/install.esd", ImageSize: 5 << 30, Total: 6 << 30}, "ESD"},
		"not windows": {stick(), winiso.Info{}, "不是 Windows"},
	}
	for name, c := range cases {
		_, err := WindowsPlan(c.d, WindowsOptions{ISO: "/x.iso", Info: c.info})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ro := stick()
	ro.ReadOnly = true
	if _, err := WindowsPlan(ro, WindowsOptions{Info: win11(1 << 30)}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only: %v", err)
	}
}

func TestRequiredWimtools(t *testing.T) {
	steps, _ := WindowsPlan(stick(), WindowsOptions{ISO: "/x.iso", Info: win11(8 << 30)})
	if pkg, missing := Required(steps)["wimlib-imagex"]; missing && pkg != "wimtools" {
		t.Errorf("wimlib-imagex maps to %q", pkg)
	}
}

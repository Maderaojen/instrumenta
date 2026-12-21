package usb

import (
	"fmt"
	"path"
	"strings"

	"github.com/Maderaojen/instrumenta/internal/sys"
	"github.com/Maderaojen/instrumenta/internal/winiso"
)

// GPT type of a Microsoft basic data partition.
const msBasicData = "EBD0A0A2-B9E5-4433-87C0-68B6B72699C7"

// SplitMB is the size of each install.swm part, under FAT32's 4 GiB.
const SplitMB = 3800

// WindowsOptions describe a Windows installer stick.
type WindowsOptions struct {
	ISO      string
	Info     winiso.Info
	Unattend bool   // write autounattend.xml (winiso.DefaultUnattend)
	Work     string // where the ISO and the stick are mounted while copying
}

// Mounts returns where the ISO and the stick are mounted during the copy.
func (o WindowsOptions) Mounts() (iso, stick string) {
	w := o.Work
	if w == "" {
		w = "/run/instrumenta/win"
	}
	return w + "/iso", w + "/usb"
}

// WindowsPlan makes a Windows installer that UEFI firmware (including a
// Mac's boot picker) can start: a dd'd Windows ISO cannot boot, because
// it is plain UDF, not a hybrid image. GPT, one FAT32 partition, the ISO's
// files copied over, and install.wim split into install.swm parts when it
// is over FAT32's 4 GiB limit; Setup reads those just the same.
func WindowsPlan(d Disk, o WindowsOptions) ([]sys.Step, error) {
	if err := writable(d); err != nil {
		return nil, err
	}
	info := o.Info
	if info.Image == "" {
		return nil, winiso.ErrNotWindows
	}
	split := info.NeedsSplit()
	if split && strings.HasSuffix(strings.ToLower(info.Image), ".esd") {
		return nil, fmt.Errorf("%s 超過 4 GB，FAT32 放不下，而 ESD 格式無法分割；請改用含 install.wim 的 ISO", info.Image)
	}
	// FAT32 overhead and the split parts' headers: leave 2 %.
	if need := info.Total + info.Total/50; need > d.Size {
		return nil, fmt.Errorf("映像檔內容 %s，隨身碟 %s，放不下", HumanSize(info.Total), HumanSize(d.Size))
	}
	isoDir, usbDir := o.Mounts()
	part := PartPath(d.Path)
	label := info.USBLabel()

	steps := UnmountPlan(d)
	for i := len(d.Parts) - 1; i >= 0; i-- {
		if d.Parts[i].Path != d.Path {
			steps = append(steps, sys.Step{Desc: "清除 " + d.Parts[i].Path + " 的檔案系統標記", Args: []string{"wipefs", "-a", d.Parts[i].Path}, Sudo: true, Optional: true})
		}
	}
	steps = append(steps,
		sys.Step{Desc: "清除分割表與檔案系統標記", Args: []string{"wipefs", "-a", d.Path}, Sudo: true},
		sys.Step{Desc: "建立 GPT 分割表與一個 Microsoft 基本資料分割區", Args: []string{"sfdisk", "--wipe", "always", "--wipe-partitions", "always", d.Path},
			Stdin: fmt.Sprintf("label: gpt\ntype=%s, name=%q\n", msBasicData, label), Sudo: true},
		sys.Step{Desc: "等待系統認出新分割區", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
		sys.Step{Desc: "清除新分割區上殘留的標記", Args: []string{"wipefs", "-a", part}, Sudo: true, Optional: true},
		sys.Step{Desc: "格式化成 FAT32（UEFI 開機需要）", Args: []string{"mkfs.vfat", "-F", "32", "-n", label, part}, Sudo: true},
		sys.Step{Desc: "建立暫時的掛載點", Args: []string{"mkdir", "-p", isoDir, usbDir}, Sudo: true},
		// -t udf: the ISO 9660 side of a Windows ISO holds only a README.
		sys.Step{Desc: "唯讀掛載 ISO", Args: []string{"mount", "-t", "udf", "-o", "ro,loop", o.ISO, isoDir}, Sudo: true},
		sys.Step{Desc: "掛載隨身碟", Args: []string{"mount", "-t", "vfat", "-o", "utf8", part, usbDir}, Sudo: true},
	)
	copyBytes := info.Total
	rsync := []string{"rsync", "-r", "--info=progress2", "--no-inc-recursive"}
	if split {
		copyBytes -= info.ImageSize
		rsync = append(rsync, "--exclude=/"+info.Image)
	}
	rsync = append(rsync, isoDir+"/", usbDir+"/")
	desc := "複製 ISO 裡的所有檔案"
	if split {
		desc = "複製 ISO 裡的檔案（" + path.Base(info.Image) + " 另外處理）"
	}
	steps = append(steps, sys.Step{Desc: desc, Args: rsync, Sudo: true, Progress: copyBytes})
	if split {
		dir := path.Dir(info.Image)
		steps = append(steps, sys.Step{
			Desc:     fmt.Sprintf("把 %s（%s）切成每份 %d MB 的 install.swm", path.Base(info.Image), HumanSize(info.ImageSize), SplitMB),
			Args:     []string{"wimlib-imagex", "split", isoDir + "/" + info.Image, usbDir + "/" + dir + "/install.swm", fmt.Sprint(SplitMB)},
			Sudo:     true,
			Progress: info.ImageSize,
		})
	}
	if o.Unattend {
		steps = append(steps, sys.Step{
			Desc:      "寫入 autounattend.xml",
			Args:      []string{"dd", "of=" + usbDir + "/autounattend.xml", "conv=fsync", "status=none"},
			Stdin:     winiso.Unattend(info.Arch, winiso.DefaultUnattend),
			StdinName: "autounattend.xml",
			Sudo:      true,
		})
	}
	steps = append(steps,
		sys.Step{Desc: "把資料確實寫進隨身碟（慢的碟要等一下）", Args: []string{"sync", "-f", usbDir}, Sudo: true},
		sys.Step{Desc: "卸載隨身碟", Args: []string{"umount", usbDir}, Sudo: true},
		sys.Step{Desc: "卸載 ISO", Args: []string{"umount", isoDir}, Sudo: true},
		sys.Step{Desc: "移除暫時的掛載點", Args: []string{"rmdir", isoDir, usbDir, path.Dir(isoDir)}, Sudo: true, Optional: true},
		sys.Step{Desc: "通知系統重新讀取分割區", Args: []string{"udevadm", "trigger", "--action=change", part}, Sudo: true, Optional: true},
		sys.Step{Desc: "等待系統更新", Args: []string{"udevadm", "settle"}, Sudo: true, Optional: true},
		sys.Step{Desc: "確認新檔案系統", Args: []string{"blkid", "-p", "-o", "value", "-s", "TYPE", part}, Sudo: true, Expect: "vfat"},
	)
	return steps, nil
}

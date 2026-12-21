// Package winiso recognises Windows installation ISOs and knows what a
// bootable USB stick made from one needs: which files, the editions in
// install.wim, and an optional autounattend.xml that lifts the Windows 11
// hardware checks the way Rufus does.
package winiso

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf16"

	"github.com/Maderaojen/instrumenta/internal/udf"
)

// FAT32MaxFile is the largest file FAT32 can hold.
const FAT32MaxFile = 1<<32 - 1

// ErrNotWindows means the image is not a Windows installation ISO.
var ErrNotWindows = errors.New("不是 Windows 安裝映像檔")

// Info describes a Windows installation ISO.
type Info struct {
	Label     string // ISO volume label, e.g. CCCOMA_X64FRE_ZH-TW_DV9
	Image     string // path of the install image inside the ISO, e.g. sources/install.wim
	ImageSize int64
	Total     int64 // bytes of all files
	Files     int
	Arch      string // amd64, arm64, x86
	Build     int    // e.g. 26300
	SPBuild   int    // e.g. 9457
	Language  string
	Editions  []string // display names, in index order
}

// Windows11 reports a Windows 11 image (build 22000 and later).
func (i Info) Windows11() bool { return i.Build >= 22000 }

// NeedsSplit reports an install image too large for FAT32.
func (i Info) NeedsSplit() bool { return i.ImageSize > FAT32MaxFile }

// Product names the release, e.g. "Windows 11（組建 26300.9457）".
func (i Info) Product() string {
	name := "Windows"
	switch {
	case i.Windows11():
		name = "Windows 11"
	case i.Build >= 10240:
		name = "Windows 10"
	}
	if i.Build > 0 {
		name += fmt.Sprintf("（組建 %d.%d，%s）", i.Build, i.SPBuild, i.Arch)
	}
	return name
}

// Label for the USB stick, within FAT32's 11 characters.
func (i Info) USBLabel() string {
	switch {
	case i.Windows11():
		return "WIN11"
	case i.Build >= 10240:
		return "WIN10"
	}
	return "WINSETUP"
}

// Inspect opens an ISO and reports whether it is a Windows installer.
func Inspect(path string) (Info, error) {
	fh, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer fh.Close()
	return inspect(fh)
}

func inspect(r io.ReaderAt) (Info, error) {
	var info Info
	fs, err := udf.Open(r)
	if err != nil {
		return info, ErrNotWindows
	}
	info.Label = volumeLabel(r)
	have := map[string]*udf.File{}
	actual := map[string]string{} // lower case → as written in the ISO
	err = fs.Walk(func(p string, f *udf.File) error {
		if f.Dir {
			return nil
		}
		info.Files++
		info.Total += f.Size
		have[strings.ToLower(p)] = f
		actual[strings.ToLower(p)] = p
		return nil
	})
	if err != nil {
		return info, err
	}
	efi := have["bootmgr.efi"] != nil || have["efi/boot/bootx64.efi"] != nil || have["efi/boot/bootaa64.efi"] != nil
	var img *udf.File
	for _, p := range []string{"sources/install.wim", "sources/install.esd"} {
		if f := have[p]; f != nil {
			img, info.Image, info.ImageSize = f, actual[p], f.Size
			break
		}
	}
	if img == nil || !efi {
		return info, ErrNotWindows
	}
	if err := readWIM(img, &info); err != nil {
		// The editions are nice to show, not needed to make the stick.
		info.Editions = nil
	}
	return info, nil
}

// volumeLabel reads the ISO 9660 volume identifier.
func volumeLabel(r io.ReaderAt) string {
	b := make([]byte, 32)
	if _, err := r.ReadAt(b, 16*2048+40); err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

type wimXML struct {
	Images []struct {
		Name     string `xml:"NAME"`
		Display  string `xml:"DISPLAYNAME"`
		Arch     int    `xml:"WINDOWS>ARCH"`
		Build    int    `xml:"WINDOWS>VERSION>BUILD"`
		SPBuild  int    `xml:"WINDOWS>VERSION>SPBUILD"`
		Language string `xml:"WINDOWS>LANGUAGES>DEFAULT"`
	} `xml:"IMAGE"`
}

// readWIM reads the XML description in a WIM (or ESD) header.
func readWIM(r io.ReaderAt, info *Info) error {
	h := make([]byte, 208)
	if _, err := r.ReadAt(h, 0); err != nil {
		return err
	}
	if !bytes.HasPrefix(h, []byte("MSWIM\x00\x00\x00")) {
		return fmt.Errorf("不是 WIM 檔")
	}
	size := binary.LittleEndian.Uint64(h[72:]) & 0x00FFFFFFFFFFFFFF
	off := binary.LittleEndian.Uint64(h[80:])
	if size < 2 || size > 8<<20 {
		return fmt.Errorf("WIM 的 XML 大小不合理：%d", size)
	}
	raw := make([]byte, size)
	if _, err := r.ReadAt(raw, int64(off)); err != nil && err != io.EOF {
		return err
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	text := strings.TrimPrefix(string(utf16.Decode(u)), "\uFEFF")
	var x wimXML
	if err := xml.Unmarshal([]byte(text), &x); err != nil {
		return err
	}
	for _, im := range x.Images {
		name := im.Display
		if name == "" {
			name = im.Name
		}
		info.Editions = append(info.Editions, name)
		if info.Build == 0 {
			info.Build, info.SPBuild, info.Language = im.Build, im.SPBuild, im.Language
			info.Arch = archName(im.Arch)
		}
	}
	return nil
}

func archName(a int) string {
	switch a {
	case 0:
		return "x86"
	case 9:
		return "amd64"
	case 12:
		return "arm64"
	}
	return "amd64"
}

// UnattendOptions picks what autounattend.xml changes. It never picks an
// edition, sets a product key, touches disks or creates users: whoever
// installs chooses those in Setup.
type UnattendOptions struct {
	BypassChecks bool // TPM 2.0, Secure Boot, CPU generation and RAM checks
	LocalAccount bool // allow setting up without a Microsoft account / network
	NoBitLocker  bool // no automatic device encryption
}

// Rufus's choices for an old PC.
var DefaultUnattend = UnattendOptions{BypassChecks: true, LocalAccount: true, NoBitLocker: true}

// Commands lists what autounattend.xml will run, by Setup pass.
func (o UnattendOptions) Commands() (windowsPE, specialize []string) {
	if o.BypassChecks {
		for _, v := range []string{"BypassTPMCheck", "BypassSecureBootCheck", "BypassCPUCheck", "BypassRAMCheck"} {
			windowsPE = append(windowsPE, `reg add HKLM\SYSTEM\Setup\LabConfig /v `+v+` /t REG_DWORD /d 1 /f`)
		}
	}
	if o.LocalAccount {
		specialize = append(specialize, `reg add HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\OOBE /v BypassNRO /t REG_DWORD /d 1 /f`)
	}
	if o.NoBitLocker {
		specialize = append(specialize, `reg add HKLM\SYSTEM\CurrentControlSet\Control\BitLocker /v PreventDeviceEncryption /t REG_DWORD /d 1 /f`)
	}
	return windowsPE, specialize
}

// Unattend renders autounattend.xml for the image's architecture.
func Unattend(arch string, o UnattendOptions) string {
	if arch == "" {
		arch = "amd64"
	}
	pe, spec := o.Commands()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<unattend xmlns="urn:schemas-microsoft-com:unattend">` + "\n")
	pass := func(name, component string, cmds []string, elem string) {
		if len(cmds) == 0 {
			return
		}
		fmt.Fprintf(&b, "  <settings pass=%q>\n", name)
		fmt.Fprintf(&b, `    <component name=%q processorArchitecture=%q language="neutral" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State" publicKeyToken="31bf3856ad364e35" versionScope="nonSxS">`+"\n", component, arch)
		fmt.Fprintf(&b, "      <%s>\n", elem)
		for i, c := range cmds {
			fmt.Fprintf(&b, "        <%sCommand wcm:action=\"add\">\n", elem)
			fmt.Fprintf(&b, "          <Order>%d</Order>\n", i+1)
			fmt.Fprintf(&b, "          <Path>%s</Path>\n", xmlEscape(c))
			fmt.Fprintf(&b, "        </%sCommand>\n", elem)
		}
		fmt.Fprintf(&b, "      </%s>\n", elem)
		b.WriteString("    </component>\n  </settings>\n")
	}
	pass("windowsPE", "Microsoft-Windows-Setup", pe, "RunSynchronous")
	pass("specialize", "Microsoft-Windows-Deployment", spec, "RunSynchronous")
	b.WriteString("</unattend>\n")
	return b.String()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

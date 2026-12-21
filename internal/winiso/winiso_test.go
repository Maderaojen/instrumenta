package winiso

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Maderaojen/instrumenta/internal/udf/udftest"
)

// wim builds a WIM header followed by its XML, as install.wim has.
func wim(xmlText string) []byte {
	u := utf16.Encode([]rune("\uFEFF" + xmlText))
	x := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(x[2*i:], c)
	}
	h := make([]byte, 208)
	copy(h, "MSWIM\x00\x00\x00")
	binary.LittleEndian.PutUint64(h[72:], uint64(len(x)))
	binary.LittleEndian.PutUint64(h[80:], 208)
	return append(h, x...)
}

const wimXMLText = `<WIM><IMAGE INDEX="1"><WINDOWS><ARCH>9</ARCH><LANGUAGES><DEFAULT>zh-TW</DEFAULT></LANGUAGES>` +
	`<VERSION><BUILD>26300</BUILD><SPBUILD>9457</SPBUILD></VERSION></WINDOWS><NAME>Windows 11 Home</NAME><DISPLAYNAME>Windows 11 家用版</DISPLAYNAME></IMAGE>` +
	`<IMAGE INDEX="2"><WINDOWS><ARCH>9</ARCH></WINDOWS><NAME>Windows 11 Pro</NAME></IMAGE></WIM>`

func TestInspectWindows(t *testing.T) {
	img := udftest.Build("CCCOMA_X64FRE_ZH-TW_DV9", map[string][]byte{
		"bootmgr.efi":          []byte("efi"),
		"efi/boot/bootx64.efi": []byte("efi"),
		"sources/Install.WIM":  wim(wimXMLText),
		"sources/boot.wim":     bytes.Repeat([]byte{1}, 5000),
		"setup.exe":            []byte("MZ"),
	})
	info, err := inspect(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	if info.Label != "CCCOMA_X64FRE_ZH-TW_DV9" || info.Image != "sources/Install.WIM" || info.Files != 5 {
		t.Errorf("info = %+v", info)
	}
	if info.Build != 26300 || info.SPBuild != 9457 || info.Arch != "amd64" || info.Language != "zh-TW" || !info.Windows11() {
		t.Errorf("version = %+v", info)
	}
	if strings.Join(info.Editions, ",") != "Windows 11 家用版,Windows 11 Pro" {
		t.Errorf("editions = %q", info.Editions)
	}
	if info.USBLabel() != "WIN11" || info.NeedsSplit() {
		t.Errorf("label %s split %v", info.USBLabel(), info.NeedsSplit())
	}
	if !strings.Contains(info.Product(), "Windows 11（組建 26300.9457，amd64）") {
		t.Errorf("product = %s", info.Product())
	}
}

func TestInspectNotWindows(t *testing.T) {
	cases := map[string]map[string][]byte{
		"linux ISO with UDF": {"casper/vmlinuz": []byte("k"), "EFI/BOOT/BOOTX64.EFI": []byte("e")},
		"wim without EFI":    {"sources/install.wim": wim(wimXMLText)},
	}
	for name, files := range cases {
		if _, err := inspect(bytes.NewReader(udftest.Build("X", files))); err != ErrNotWindows {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := inspect(bytes.NewReader(make([]byte, 1<<20))); err != ErrNotWindows {
		t.Errorf("plain bytes: %v", err)
	}
}

// An ESD image and an unreadable XML still make a usable Info.
func TestInspectESD(t *testing.T) {
	img := udftest.Build("ESD-ISO", map[string][]byte{
		"bootmgr.efi":         []byte("efi"),
		"sources/install.esd": []byte("not a wim"),
	})
	info, err := inspect(bytes.NewReader(img))
	if err != nil || info.Image != "sources/install.esd" || info.Editions != nil || info.USBLabel() != "WINSETUP" {
		t.Errorf("esd = %+v, %v", info, err)
	}
}

func TestUnattend(t *testing.T) {
	x := Unattend("amd64", DefaultUnattend)
	var doc struct {
		XMLName  xml.Name
		Settings []struct {
			Pass      string `xml:"pass,attr"`
			Component struct {
				Name  string   `xml:"name,attr"`
				Arch  string   `xml:"processorArchitecture,attr"`
				Paths []string `xml:"RunSynchronous>RunSynchronousCommand>Path"`
				Order []int    `xml:"RunSynchronous>RunSynchronousCommand>Order"`
			} `xml:"component"`
		} `xml:"settings"`
	}
	if err := xml.Unmarshal([]byte(x), &doc); err != nil {
		t.Fatalf("not valid XML: %v\n%s", err, x)
	}
	if doc.XMLName.Space != "urn:schemas-microsoft-com:unattend" || len(doc.Settings) != 2 {
		t.Fatalf("doc = %+v", doc)
	}
	pe, spec := doc.Settings[0], doc.Settings[1]
	if pe.Pass != "windowsPE" || pe.Component.Name != "Microsoft-Windows-Setup" || pe.Component.Arch != "amd64" || len(pe.Component.Paths) != 4 {
		t.Errorf("windowsPE = %+v", pe)
	}
	for _, v := range []string{"BypassTPMCheck", "BypassSecureBootCheck", "BypassCPUCheck", "BypassRAMCheck"} {
		if !strings.Contains(strings.Join(pe.Component.Paths, "\n"), `HKLM\SYSTEM\Setup\LabConfig /v `+v+` /t REG_DWORD /d 1 /f`) {
			t.Errorf("missing %s", v)
		}
	}
	if spec.Pass != "specialize" || spec.Component.Name != "Microsoft-Windows-Deployment" || len(spec.Component.Paths) != 2 ||
		!strings.Contains(spec.Component.Paths[0], "BypassNRO") || !strings.Contains(spec.Component.Paths[1], "PreventDeviceEncryption") {
		t.Errorf("specialize = %+v", spec)
	}
	if pe.Component.Order[3] != 4 {
		t.Errorf("order = %v", pe.Component.Order)
	}
	// Choices that belong to whoever installs must never be made here.
	for _, forbidden := range []string{"ProductKey", "DiskConfiguration", "UserAccounts", "ImageInstall", "WillShowUI", "AutoLogon"} {
		if strings.Contains(x, forbidden) {
			t.Errorf("autounattend.xml sets %s", forbidden)
		}
	}
	if got := Unattend("arm64", UnattendOptions{NoBitLocker: true}); strings.Contains(got, "windowsPE") || !strings.Contains(got, `processorArchitecture="arm64"`) {
		t.Errorf("partial = %s", got)
	}
}

// WINDOWS_ISO=/path/to/Win11.iso go test ./internal/winiso/ checks a real image.
func TestRealISO(t *testing.T) {
	p := os.Getenv("WINDOWS_ISO")
	if p == "" {
		t.Skip("set WINDOWS_ISO to run")
	}
	info, err := Inspect(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", info)
}

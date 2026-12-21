package udf

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"strings"
	"testing"
	"unicode/utf16"
)

// image builds a small UDF image in memory.
type image struct{ b []byte }

const partStart = 300

func (im *image) sector(n int) []byte {
	need := (n + 1) * sectorSize
	if len(im.b) < need {
		im.b = append(im.b, make([]byte, need-len(im.b))...)
	}
	return im.b[n*sectorSize : need]
}
func (im *image) block(lbn int) []byte { return im.sector(partStart + lbn) }

func put16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }
func put32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }
func put64(b []byte, off int, v uint64) { binary.LittleEndian.PutUint64(b[off:], v) }

func name8(s string) []byte { return append([]byte{8}, s...) }
func name16(s string) []byte {
	b := []byte{16}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u>>8), byte(u))
	}
	return b
}

func fid(name []byte, lbn uint32, char byte) []byte {
	b := make([]byte, 38)
	put16(b, 0, tagFID)
	b[18], b[19] = char, byte(len(name))
	put32(b, 24, lbn)
	b = append(b, name...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// fe writes a File Entry; ads are raw allocation descriptors.
func fe(b []byte, ext bool, dir bool, size uint64, adType uint16, ads []byte) {
	tag, base, lad := uint16(tagFE), 176, 172
	if ext {
		tag, base, lad = tagEFE, 216, 212
	}
	put16(b, 0, tag)
	if dir {
		b[27] = icbDir
	} else {
		b[27] = 5
	}
	put16(b, 34, adType)
	put64(b, 56, size)
	put32(b, lad, uint32(len(ads)))
	copy(b[base:], ads)
}

func short(length, lbn uint32) []byte {
	b := make([]byte, 8)
	put32(b, 0, length)
	put32(b, 4, lbn)
	return b
}
func long(length, lbn uint32) []byte {
	b := make([]byte, 16)
	put32(b, 0, length)
	put32(b, 4, lbn)
	return b
}

func build(t *testing.T) []byte {
	im := &image{}
	copy(im.sector(16)[1:], "BEA01")
	copy(im.sector(17)[1:], "NSR02")
	avdp := im.sector(256)
	put16(avdp, 0, tagAVDP)
	put32(avdp, 16, 3*sectorSize)
	put32(avdp, 20, 32)
	pd := im.sector(32)
	put16(pd, 0, tagPD)
	put32(pd, 188, partStart)
	lvd := im.sector(33)
	put16(lvd, 0, tagLVD)
	put32(lvd, 212, sectorSize)
	put32(lvd, 248, sectorSize)
	put32(lvd, 252, 0) // FSD at lbn 0
	put32(lvd, 268, 1)
	lvd[440], lvd[441] = 1, 6
	put16(im.sector(34), 0, tagTerm)

	fsd := im.block(0)
	put16(fsd, 0, tagFSD)
	put32(fsd, 404, 1) // root at lbn 1

	// Root: FE with short_ad pointing at lbn 2.
	var root []byte
	root = append(root, fid(nil, 1, charDir|charParent)...)
	root = append(root, fid(name8("sources"), 3, charDir)...)
	root = append(root, fid(name8("bootmgr.efi"), 5, 0)...)
	root = append(root, fid(name8("gone.txt"), 5, charDeleted)...)
	root = append(root, fid(name16("說明.txt"), 8, 0)...)
	fe(im.block(1), false, true, uint64(len(root)), 0, short(uint32(len(root)), 2))
	copy(im.block(2), root)

	// sources: directory data embedded in its (extended) entry.
	src := fid(name8("Install.WIM"), 6, 0)
	fe(im.block(3), true, true, uint64(len(src)), 3, src)

	// bootmgr.efi: 10 bytes embedded.
	fe(im.block(5), false, false, 10, 3, []byte("EFI-BOOT!!"))

	// Install.WIM: long_ad, one recorded block and 100 unrecorded bytes.
	ads := append(long(sectorSize, 7), long(1<<30|100, 0)...)
	fe(im.block(6), true, false, sectorSize+100, 1, ads)
	copy(im.block(7), "MSWIM\x00\x00\x00rest")

	fe(im.block(8), false, false, 3, 3, []byte("abc"))
	return im.b
}

func TestReadSynthetic(t *testing.T) {
	fs, err := Open(bytes.NewReader(build(t)))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	if err := fs.Walk(func(p string, f *File) error {
		paths = append(paths, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(paths, ","); got != "sources,sources/Install.WIM,bootmgr.efi,說明.txt" {
		t.Errorf("walk = %s", got)
	}
	w, err := fs.Lookup("SOURCES/install.wim")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.NewSectionReader(w, 0, w.Size))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != sectorSize+100 || !bytes.HasPrefix(data, []byte("MSWIM\x00\x00\x00rest")) || data[len(data)-1] != 0 {
		t.Errorf("wim data: %d bytes %q", len(data), data[:12])
	}
	b, _ := fs.Lookup("/bootmgr.efi")
	buf := make([]byte, 10)
	if n, _ := b.ReadAt(buf, 0); n != 10 || string(buf) != "EFI-BOOT!!" {
		t.Errorf("embedded = %q", buf[:n])
	}
	if _, err := fs.Lookup("efi/boot/bootx64.efi"); !IsNotFound(err) {
		t.Errorf("missing path: %v", err)
	}
}

func TestNotUDF(t *testing.T) {
	if _, err := Open(bytes.NewReader(make([]byte, 300*sectorSize))); err != ErrNotUDF {
		t.Errorf("zeros: %v", err)
	}
	if _, err := Open(bytes.NewReader([]byte("short"))); err != ErrNotUDF {
		t.Errorf("tiny: %v", err)
	}
}

// Corrupt directory data must fail, not loop or panic.
func TestCorrupt(t *testing.T) {
	img := build(t)
	copy(img[(partStart+2)*sectorSize:], []byte{0xff, 0xff})
	fs, err := Open(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Walk(func(string, *File) error { return nil }); err == nil {
		t.Error("corrupt directory accepted")
	}
}

// UDF_ISO=/path/to/windows.iso go test ./internal/udf/ checks a real image.
func TestRealISO(t *testing.T) {
	p := os.Getenv("UDF_ISO")
	if p == "" {
		t.Skip("set UDF_ISO to a Windows ISO to run")
	}
	fh, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	fs, err := Open(fh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Lookup("sources/install.wim"); err != nil {
		if _, err2 := fs.Lookup("sources/install.esd"); err2 != nil {
			t.Fatal(err)
		}
	}
}

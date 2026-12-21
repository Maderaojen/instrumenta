// Package udf reads files from a UDF image (ECMA-167 / OSTA UDF 1.02–1.50),
// the file system of Windows installation ISOs, without mounting it.
// Their ISO 9660 side holds only a README, so the real contents can be
// seen only through UDF. Read-only, no root needed; the metadata
// partition of UDF 2.50+ is not supported.
package udf

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const sectorSize = 2048

// Limits against broken or hostile images.
const (
	maxDirBytes = 16 << 20
	maxExtents  = 1 << 16
	maxDepth    = 32
	maxFiles    = 200000
)

// ErrNotUDF means the image has no UDF file system.
var ErrNotUDF = errors.New("不是 UDF 映像檔")

// Tag identifiers (ECMA-167 3/7.2.1 and 4/7.2.1).
const (
	tagAVDP     = 2
	tagPD       = 5
	tagLVD      = 6
	tagTerm     = 8
	tagFSD      = 256
	tagFID      = 257
	tagFE       = 261
	tagEFE      = 266
	icbDir      = 4
	charDir     = 0x02
	charDeleted = 0x04
	charParent  = 0x08
)

// FS is an opened UDF image.
type FS struct {
	r         io.ReaderAt
	block     int64 // logical block size
	partStart int64 // first sector of the partition
	root      longAD
	files     int
}

type longAD struct {
	length uint32
	lbn    uint32
}

// extent is a run of the file's bytes; pos < 0 means not recorded (zeros).
type extent struct {
	pos, length int64
}

// File is a file or directory in the image.
type File struct {
	fs       *FS
	Name     string
	Dir      bool
	Size     int64
	extents  []extent
	embedded []byte
}

func le16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }
func le32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }
func le64(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off:]) }

func (fs *FS) readSector(n int64) ([]byte, error) {
	b := make([]byte, sectorSize)
	if _, err := fs.r.ReadAt(b, n*sectorSize); err != nil {
		return nil, err
	}
	return b, nil
}

// Open reads the volume structures.
func Open(r io.ReaderAt) (*FS, error) {
	fs := &FS{r: r, block: sectorSize}
	avdp, err := fs.readSector(256)
	if err != nil || le16(avdp, 0) != tagAVDP {
		return nil, ErrNotUDF
	}
	vdsLen, vdsLoc := int64(le32(avdp, 16)), int64(le32(avdp, 20))
	var fsd longAD
	havePD, haveLVD := false, false
	for i := int64(0); i < vdsLen/sectorSize && i < 64; i++ {
		d, err := fs.readSector(vdsLoc + i)
		if err != nil {
			return nil, err
		}
		switch le16(d, 0) {
		case tagPD:
			fs.partStart = int64(le32(d, 188))
			havePD = true
		case tagLVD:
			fs.block = int64(le32(d, 212))
			fsd = longAD{le32(d, 248), le32(d, 252)}
			n, off := int(le32(d, 268)), 440
			for j := 0; j < n && off+2 <= len(d); j++ {
				typ, l := d[off], int(d[off+1])
				if typ != 1 {
					return nil, fmt.Errorf("不支援的 UDF 分割對應（類型 %d，可能是 UDF 2.50 以上）", typ)
				}
				if l == 0 {
					break
				}
				off += l
			}
			haveLVD = true
		case tagTerm:
			i = vdsLen // done
		}
	}
	if !havePD || !haveLVD || fs.block != sectorSize {
		return nil, ErrNotUDF
	}
	d, err := fs.readBlock(int64(fsd.lbn))
	if err != nil {
		return nil, err
	}
	if le16(d, 0) != tagFSD {
		return nil, fmt.Errorf("UDF：找不到 File Set Descriptor")
	}
	fs.root = longAD{le32(d, 400), le32(d, 404)}
	return fs, nil
}

// readBlock reads a logical block of the partition.
func (fs *FS) readBlock(lbn int64) ([]byte, error) {
	b := make([]byte, fs.block)
	if _, err := fs.r.ReadAt(b, (fs.partStart+lbn)*fs.block); err != nil {
		return nil, err
	}
	return b, nil
}

// entry reads the File Entry at lbn.
func (fs *FS) entry(lbn int64, name string) (*File, error) {
	fs.files++
	if fs.files > maxFiles {
		return nil, fmt.Errorf("UDF：檔案太多")
	}
	d, err := fs.readBlock(lbn)
	if err != nil {
		return nil, err
	}
	var lEA, lAD, base int
	switch le16(d, 0) {
	case tagFE:
		lEA, lAD, base = int(le32(d, 168)), int(le32(d, 172)), 176
	case tagEFE:
		lEA, lAD, base = int(le32(d, 208)), int(le32(d, 212)), 216
	default:
		return nil, fmt.Errorf("UDF：%s 不是檔案項目", name)
	}
	start := base + lEA
	if lEA < 0 || lAD < 0 || start+lAD > len(d) {
		return nil, fmt.Errorf("UDF：%s 的檔案項目損壞", name)
	}
	f := &File{fs: fs, Name: name, Dir: d[27] == icbDir, Size: int64(le64(d, 56))}
	ads := d[start : start+lAD]
	switch le16(d, 34) & 7 {
	case 0: // short_ad
		for i := 0; i+8 <= len(ads); i += 8 {
			if !f.addExtent(le32(ads, i), le32(ads, i+4)) {
				break
			}
		}
	case 1: // long_ad
		for i := 0; i+16 <= len(ads); i += 16 {
			if !f.addExtent(le32(ads, i), le32(ads, i+4)) {
				break
			}
		}
	case 3: // data inside the entry
		f.embedded = ads
	default:
		return nil, fmt.Errorf("UDF：%s 用了不支援的配置方式", name)
	}
	if len(f.extents) > maxExtents {
		return nil, fmt.Errorf("UDF：%s 片段太多", name)
	}
	return f, nil
}

// addExtent appends an allocation descriptor; false ends the list.
func (f *File) addExtent(raw, lbn uint32) bool {
	length, kind := int64(raw&0x3FFFFFFF), raw>>30
	if length == 0 {
		return false
	}
	switch kind {
	case 0: // recorded
		f.extents = append(f.extents, extent{(f.fs.partStart + int64(lbn)) * f.fs.block, length})
	case 1, 2: // allocated or not, but not recorded: reads as zeros
		f.extents = append(f.extents, extent{-1, length})
	default: // continuation of the descriptors elsewhere: not supported
		return false
	}
	return true
}

// ReadAt reads the file's contents.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.Size {
		return 0, io.EOF
	}
	if f.embedded != nil {
		n := copy(p, f.embedded[min(off, int64(len(f.embedded))):])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}
	n := 0
	pos := int64(0)
	for _, e := range f.extents {
		if n == len(p) || off >= f.Size {
			break
		}
		if off >= pos+e.length {
			pos += e.length
			continue
		}
		in := off - pos
		want := min(int64(len(p)-n), e.length-in, f.Size-off)
		if e.pos < 0 {
			clear(p[n : n+int(want)])
		} else if _, err := f.fs.r.ReadAt(p[n:n+int(want)], e.pos+in); err != nil {
			return n, err
		}
		n += int(want)
		off += want
		pos += e.length
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Root returns the root directory.
func (fs *FS) Root() (*File, error) { return fs.entry(int64(fs.root.lbn), "") }

// ReadDir lists a directory, without "." and "..".
func (fs *FS) ReadDir(dir *File) ([]*File, error) {
	if !dir.Dir {
		return nil, fmt.Errorf("%s 不是資料夾", dir.Name)
	}
	if dir.Size > maxDirBytes {
		return nil, fmt.Errorf("UDF：資料夾 %s 太大", dir.Name)
	}
	data := make([]byte, dir.Size)
	if _, err := dir.ReadAt(data, 0); err != nil && err != io.EOF {
		return nil, err
	}
	var out []*File
	for off := 0; off+38 <= len(data); {
		if le16(data, off) != tagFID {
			return nil, fmt.Errorf("UDF：資料夾 %s 損壞", dir.Name)
		}
		char, lFI := data[off+18], int(data[off+19])
		lbn := le32(data, off+24)
		lIU := int(le16(data, off+36))
		nameAt := off + 38 + lIU
		end := nameAt + lFI
		if end > len(data) {
			return nil, fmt.Errorf("UDF：資料夾 %s 損壞", dir.Name)
		}
		name := decodeName(data[nameAt:end])
		off = (end + 3) &^ 3
		if char&(charParent|charDeleted) != 0 || name == "" {
			continue
		}
		f, err := fs.entry(int64(lbn), name)
		if err != nil {
			return nil, err
		}
		f.Dir = f.Dir || char&charDir != 0
		out = append(out, f)
	}
	return out, nil
}

// decodeName reads an OSTA compressed unicode name.
func decodeName(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	switch b[0] {
	case 8:
		r := make([]rune, len(b)-1)
		for i, c := range b[1:] {
			r[i] = rune(c)
		}
		return string(r)
	case 16:
		u := make([]uint16, (len(b)-1)/2)
		for i := range u {
			u[i] = uint16(b[1+2*i])<<8 | uint16(b[2+2*i])
		}
		return string(utf16.Decode(u))
	}
	return ""
}

// Lookup finds a path such as "sources/install.wim", ignoring case like
// Windows does.
func (fs *FS) Lookup(path string) (*File, error) {
	cur, err := fs.Root()
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		list, err := fs.ReadDir(cur)
		if err != nil {
			return nil, err
		}
		var next *File
		for _, f := range list {
			if strings.EqualFold(f.Name, part) {
				next = f
				break
			}
		}
		if next == nil {
			return nil, fmt.Errorf("%s: %w", path, errNotFound)
		}
		cur = next
	}
	return cur, nil
}

var errNotFound = errors.New("找不到")

// IsNotFound reports whether Lookup failed because the path is missing.
func IsNotFound(err error) bool { return errors.Is(err, errNotFound) }

// Walk calls fn for every file and directory, depth first, with
// "/"-separated paths relative to the root.
func (fs *FS) Walk(fn func(path string, f *File) error) error {
	root, err := fs.Root()
	if err != nil {
		return err
	}
	return fs.walk(root, "", 0, fn)
}

func (fs *FS) walk(dir *File, prefix string, depth int, fn func(string, *File) error) error {
	if depth > maxDepth {
		return fmt.Errorf("UDF：資料夾太深")
	}
	list, err := fs.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range list {
		p := prefix + f.Name
		if err := fn(p, f); err != nil {
			return err
		}
		if f.Dir {
			if err := fs.walk(f, p+"/", depth+1, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

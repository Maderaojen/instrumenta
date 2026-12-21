package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// archivePreviewer lists what is inside zip and tar archives.
type archivePreviewer struct{}

func (archivePreviewer) Name() string { return "壓縮檔" }
func (archivePreviewer) Deps() []Dep  { return nil }

func (archivePreviewer) Match(f File) bool {
	zipHead := bytes.HasPrefix(f.Head, []byte("PK\x03\x04")) || bytes.HasPrefix(f.Head, []byte("PK\x05\x06"))
	gz := bytes.HasPrefix(f.Head, []byte{0x1f, 0x8b})
	tarHead := len(f.Head) > 262 && string(f.Head[257:262]) == "ustar"
	return zipHead || tarHead || (gz && (strings.HasSuffix(strings.ToLower(f.Name), ".tar.gz") || f.Ext == ".tgz"))
}

const maxEntries = 5000

func (archivePreviewer) Preview(_ context.Context, f File, _ Limits) (Result, error) {
	type entry struct {
		name string
		size int64
		dir  bool
	}
	var entries []entry
	var format string
	if bytes.HasPrefix(f.Head, []byte("PK")) {
		format = "ZIP 壓縮檔"
		zr, err := zip.OpenReader(f.Path)
		if err != nil {
			return Result{}, err
		}
		defer zr.Close()
		for _, zf := range zr.File {
			// Names in old zips from Windows may not be UTF-8 (often Big5).
			name := zf.Name
			if zf.NonUTF8 {
				name, _ = Decode([]byte(name))
			}
			entries = append(entries, entry{name, int64(zf.UncompressedSize64), zf.FileInfo().IsDir()})
			if len(entries) >= maxEntries {
				break
			}
		}
	} else {
		format = "TAR 封存檔"
		fh, err := os.Open(f.Path)
		if err != nil {
			return Result{}, err
		}
		defer fh.Close()
		var r io.Reader = fh
		if bytes.HasPrefix(f.Head, []byte{0x1f, 0x8b}) {
			format = "TAR.GZ 壓縮檔"
			gz, err := gzip.NewReader(fh)
			if err != nil {
				return Result{}, err
			}
			defer gz.Close()
			r = gz
		}
		tr := tar.NewReader(r)
		for len(entries) < maxEntries {
			h, err := tr.Next()
			if err != nil {
				break
			}
			entries = append(entries, entry{h.Name, h.Size, h.Typeflag == tar.TypeDir})
		}
	}
	var total int64
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		total += e.size
		if e.dir {
			lines = append(lines, fmt.Sprintf("%10s  %s", "", Clean(e.name)))
		} else {
			lines = append(lines, fmt.Sprintf("%10s  %s", humanSize(e.size), Clean(e.name)))
		}
	}
	r := Result{Kind: KindText, Format: format, Lines: lines,
		Info: []string{"項目\t" + itoa(len(entries)), "解壓後\t" + humanSize(total)}}
	if len(entries) >= maxEntries {
		r.Truncated, r.Note = true, "只列出前 "+itoa(maxEntries)+" 項"
	}
	return r, nil
}

// binaryPreviewer is the fallback: what the file is, and its first bytes.
type binaryPreviewer struct{}

func (binaryPreviewer) Name() string      { return "檔案" }
func (binaryPreviewer) Deps() []Dep       { return nil }
func (binaryPreviewer) Match(f File) bool { return true }

func (binaryPreviewer) Preview(_ context.Context, f File, _ Limits) (Result, error) {
	kind := http.DetectContentType(f.Head)
	head := f.Head
	if len(head) > 512 {
		head = head[:512]
	}
	return Result{
		Kind:   KindText,
		Format: "二進位檔",
		Lines:  SplitLines(hex.Dump(head)),
		Info:   []string{"類型\t" + kind},
		Note:   "無法以文字或圖片顯示；以下是開頭 " + itoa(len(head)) + " 個位元組",
	}, nil
}

// Package preview turns a file into something a terminal can show: lines of
// text, an image, or a few facts about the file. It knows formats, not
// screens; internal/previewui draws what it returns.
//
// Each format is a Previewer in an ordered registry. The first one whose
// Match accepts the file produces the Result, so specific formats come
// before general ones and the binary fallback comes last. A format that
// needs an outside program says so through Deps; when one is missing,
// Open returns a Missing result naming the package to install, and the
// screen offers to install it.
package preview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

// Kind is what a Result holds.
type Kind int

const (
	KindText    Kind = iota // Lines (and maybe Styled)
	KindImage               // Image
	KindInfo                // Info only: the file cannot be shown
	KindMissing             // a needed program is missing: Deps
)

// Dep is an outside program a previewer runs, and the package that has it.
type Dep struct {
	Program string
	Package string
}

// File is the file being previewed, with its first bytes for sniffing.
type File struct {
	Path string
	Name string
	Ext  string // lower case, with the dot: ".jpg"
	Size int64
	Mod  time.Time
	Head []byte // up to SniffBytes from the start
}

// Result is a preview.
type Result struct {
	Kind   Kind
	Format string   // human name: "文字（Big5）", "JPEG 圖片", "Word 文件"
	Lines  []string // plain text, one line each, control characters removed
	Styled []string // the same lines with ANSI colour, or nil
	Image  image.Image
	Info   []string // label/value facts, "標籤\t值"
	Note   string   // a caveat: "只顯示文字，沒有排版"
	Deps   []Dep    // for KindMissing
	// Truncated is set when only the start of a large file was read.
	Truncated bool
}

// Previewer handles one family of formats.
type Previewer interface {
	Name() string
	Match(f File) bool
	Deps() []Dep // outside programs needed; nil when pure Go
	Preview(ctx context.Context, f File, lim Limits) (Result, error)
}

// Limits keep a preview from reading or decoding too much.
type Limits struct {
	TextBytes   int64 // read at most this much text
	ImagePixels int   // refuse to decode larger images
	ImageEdge   int   // shrink decoded images to at most this many pixels a side
	Unzipped    int64 // read at most this much from inside a zip (office files)
	Columns     int   // for tables: widest column
}

// DefaultLimits suit a quick look.
var DefaultLimits = Limits{TextBytes: 4 << 20, ImagePixels: 120_000_000, ImageEdge: 2560, Unzipped: 32 << 20, Columns: 40}

// SniffBytes is how much of a file is read to tell its format.
const SniffBytes = 8192

// registry is ordered: specific formats first, the binary fallback last.
var registry = []Previewer{
	imagePreviewer{},
	heicPreviewer{},
	psdPreviewer{},
	officePreviewer{},
	pdfPreviewer{},
	docPreviewer{},
	archivePreviewer{},
	mediaPreviewer{},
	tablePreviewer{},
	textPreviewer{},
	binaryPreviewer{},
}

// Previewers lists the registry, for documentation and tests.
func Previewers() []Previewer { return registry }

// Stat reads what Open needs to know about a file.
func Stat(path string) (File, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return File{}, err
	}
	if fi.IsDir() {
		return File{}, errors.New("這是資料夾")
	}
	f := File{
		Path: path,
		Name: filepath.Base(path),
		Ext:  strings.ToLower(filepath.Ext(path)),
		Size: fi.Size(),
		Mod:  fi.ModTime(),
	}
	if !fi.Mode().IsRegular() {
		return f, nil // a device or a pipe: never read it
	}
	fh, err := os.Open(path)
	if err != nil {
		return f, err
	}
	defer fh.Close()
	buf := make([]byte, SniffBytes)
	n, _ := io.ReadFull(fh, buf)
	f.Head = buf[:n]
	return f, nil
}

// Find returns the previewer that will handle f.
func Find(f File) Previewer {
	for _, p := range registry {
		if p.Match(f) {
			return p
		}
	}
	return binaryPreviewer{}
}

// Open previews the file at path.
func Open(ctx context.Context, path string, lim Limits) (Result, error) {
	f, err := Stat(path)
	if err != nil {
		return Result{}, err
	}
	p := Find(f)
	if missing := MissingDeps(p.Deps()); len(missing) > 0 {
		return Result{
			Kind:   KindMissing,
			Format: p.Name(),
			Deps:   missing,
			Info:   fileInfo(f),
		}, nil
	}
	r, err := p.Preview(ctx, f, lim)
	if err != nil {
		// Fall back to facts about the file rather than an empty screen.
		return Result{Kind: KindInfo, Format: p.Name(), Info: fileInfo(f), Note: "無法預覽：" + err.Error()}, nil
	}
	if r.Format == "" {
		r.Format = p.Name()
	}
	r.Info = append(fileInfo(f), r.Info...)
	return r, nil
}

// MissingDeps returns the deps whose program is not installed.
func MissingDeps(deps []Dep) []Dep {
	var out []Dep
	for _, d := range deps {
		if !sys.Have(d.Program) {
			out = append(out, d)
		}
	}
	return out
}

// Packages lists the packages of deps, once each.
func Packages(deps []Dep) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range deps {
		if !seen[d.Package] {
			seen[d.Package] = true
			out = append(out, d.Package)
		}
	}
	return out
}

func fileInfo(f File) []string {
	return []string{
		"檔名\t" + Clean(f.Name),
		"大小\t" + humanSize(f.Size),
		"修改時間\t" + f.Mod.Format("2006-01-02 15:04:05"),
	}
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f, u := float64(n), "KMGTPE"
	i := -1
	for f >= 1024 && i < len(u)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %cB", f, u[i])
}

// readHead reads at most n bytes of a file and reports whether it stopped early.
func readHead(path string, n int64) ([]byte, bool, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer fh.Close()
	b, err := io.ReadAll(io.LimitReader(fh, n+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(b)) > n {
		return b[:n], true, nil
	}
	return b, false, nil
}

func hasExt(f File, exts ...string) bool {
	for _, e := range exts {
		if f.Ext == e {
			return true
		}
	}
	return false
}

// IsImage reports whether f is shown as a picture (the gallery), rather
// than as text.
func IsImage(f File) bool {
	switch Find(f).(type) {
	case imagePreviewer, psdPreviewer, heicPreviewer:
		return true
	}
	return false
}

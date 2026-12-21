package previewui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"github.com/Maderaojen/instrumenta/internal/preview"
	"github.com/Maderaojen/instrumenta/internal/termimg"
)

// GalleryDoneMsg reports which picture the gallery ended on.
type GalleryDoneMsg struct {
	Path string
	Err  error
}

// Gallery shows pictures full screen, one at a time, with ← → through
// the others in the same folder. It runs outside Bubble Tea (tea.Exec),
// because a pixel image cannot live inside a text renderer that redraws
// lines: the terminal is handed over, the picture drawn, keys read raw.
type Gallery struct {
	paths []string // the folder's files; non-pictures are skipped
	index int
	proto termimg.Protocol
	tmux  bool

	in  io.Reader
	out io.Writer

	showInfo bool
	cache    map[string]preview.Result
}

// NewGallery opens paths[index]; the others are reached with ← →.
func NewGallery(paths []string, index int) *Gallery {
	return &Gallery{
		paths: paths,
		index: index,
		proto: termimg.Detect(os.Getenv),
		tmux:  termimg.InTmux(),
		cache: map[string]preview.Result{},
	}
}

// Cmd runs the gallery and reports back with GalleryDoneMsg.
func (g *Gallery) Cmd() tea.Cmd {
	return tea.Exec(g, func(err error) tea.Msg {
		return GalleryDoneMsg{Path: g.paths[g.index], Err: err}
	})
}

func (g *Gallery) SetStdin(r io.Reader)  { g.in = r }
func (g *Gallery) SetStdout(w io.Writer) { g.out = w }
func (g *Gallery) SetStderr(io.Writer)   {}

// Run is called by tea.Exec with the terminal released.
func (g *Gallery) Run() error {
	if g.in == nil {
		g.in = os.Stdin
	}
	if g.out == nil {
		g.out = os.Stdout
	}
	fd := int(os.Stdin.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, state)
	fmt.Fprint(g.out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(g.out, termimg.Clear(g.proto, g.tmux)+"\x1b[2J\x1b[?25h\x1b[?1049l")

	g.draw(fd)
	buf := make([]byte, 16)
	for {
		n, err := g.in.Read(buf)
		if err != nil {
			return nil
		}
		switch keyName(buf[:n]) {
		case "quit":
			return nil
		case "prev":
			g.step(-1)
		case "next":
			g.step(1)
		case "first":
			g.index = 0
			g.step(0)
		case "last":
			g.index = len(g.paths) - 1
			g.step(0)
		case "info":
			g.showInfo = !g.showInfo
		default:
			continue
		}
		g.draw(fd)
	}
}

// keyName maps raw key bytes to an action.
func keyName(b []byte) string {
	switch string(b) {
	case "q", "\x1b", "\x03", "\r":
		return "quit"
	case "\x1b[D", "\x1bOD", "\x1b[A", "\x1bOA", "h", "k", "p", "b", "\x7f":
		return "prev"
	case "\x1b[C", "\x1bOC", "\x1b[B", "\x1bOB", "l", "j", "n", " ":
		return "next"
	case "g", "\x1b[H", "\x1bOH":
		return "first"
	case "G", "\x1b[F", "\x1bOF":
		return "last"
	case "i":
		return "info"
	}
	return ""
}

// step moves to the next picture in direction d, skipping other files.
// d = 0 means: this one if it is a picture, else the next.
func (g *Gallery) step(d int) {
	n := len(g.paths)
	start := g.index
	if d == 0 {
		d = 1
		if g.isPicture(g.index) {
			return
		}
	}
	for i := 1; i < n; i++ {
		j := ((start+d*i)%n + n) % n
		if g.isPicture(j) {
			g.index = j
			return
		}
	}
}

func (g *Gallery) isPicture(i int) bool {
	f, err := preview.Stat(g.paths[i])
	return err == nil && preview.IsImage(f)
}

func (g *Gallery) load(path string) preview.Result {
	if r, ok := g.cache[path]; ok {
		return r
	}
	r, err := preview.Open(context.Background(), path, preview.DefaultLimits)
	if err != nil {
		r = preview.Result{Kind: preview.KindInfo, Note: err.Error()}
	}
	// Keep a few decoded pictures for quick back-and-forth.
	if len(g.cache) > 6 {
		g.cache = map[string]preview.Result{}
	}
	g.cache[path] = r
	return r
}

func (g *Gallery) position() (int, int) {
	pos, total := 0, 0
	for i := range g.paths {
		if g.isPictureCheap(i) {
			total++
			if i <= g.index {
				pos++
			}
		}
	}
	return pos, total
}

// isPictureCheap guesses from the name, for the counter only.
func (g *Gallery) isPictureCheap(i int) bool {
	p := strings.ToLower(g.paths[i])
	for _, e := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".heic", ".heif", ".avif", ".psd"} {
		if strings.HasSuffix(p, e) {
			return true
		}
	}
	return false
}

func (g *Gallery) draw(fd int) {
	cols, rows, err := term.GetSize(fd)
	if err != nil || cols < 10 || rows < 5 {
		cols, rows = 80, 24
	}
	w := g.out
	path := g.paths[g.index]
	fmt.Fprint(w, termimg.Clear(g.proto, g.tmux)+"\x1b[2J\x1b[H")

	// Title, then a loading note while the picture decodes.
	pos, total := g.position()
	title := fmt.Sprintf("\x1b[1m%s\x1b[0m", preview.Clean(baseName(path)))
	counter := fmt.Sprintf("\x1b[2m%d/%d · %s\x1b[0m", pos, total, g.proto)
	fmt.Fprintf(w, "%s  %s\r\n\x1b[2m讀取中…\x1b[0m", title, counter)

	res := g.load(path)
	fmt.Fprint(w, "\r\x1b[2K") // clear the loading note

	top := 2
	if g.showInfo {
		for i, kv := range append([]string{"格式\t" + res.Format}, res.Info...) {
			k, v, _ := strings.Cut(kv, "\t")
			fmt.Fprintf(w, "\x1b[%d;1H\x1b[2m%-8s\x1b[0m %s", 2+i, k, v)
			top = 3 + i
		}
	}
	footer := "\x1b[2m← → 上一張／下一張 · i 資訊 · q 返回\x1b[0m"
	fmt.Fprintf(w, "\x1b[%d;1H%s", rows, footer)

	boxRows := rows - top - 1
	if res.Kind != preview.KindImage || res.Image == nil {
		msg := "無法顯示這張圖片"
		if res.Note != "" {
			msg += "：" + res.Note
		}
		if res.Kind == preview.KindMissing {
			msg = "需要先安裝 " + strings.Join(preview.Packages(res.Deps), " ") + "：按 q 返回，在清單上按 enter 會出現安裝按鈕"
		}
		fmt.Fprintf(w, "\x1b[%d;1H%s", top+1, msg)
		return
	}
	cell := termimg.CellSize(fd)
	ic, ir := termimg.FitCells(res.Image, cols, boxRows, cell)
	if g.proto == termimg.Blocks {
		// Half blocks: two pixel rows per cell, cells are about twice as tall as wide.
		ic, ir = termimg.FitCells(res.Image, cols, boxRows, termimg.Cell{W: 1, H: 2})
	}
	x := (cols-ic)/2 + 1
	y := top + (boxRows-ir)/2 + 1
	seq, err := termimg.Render(g.proto, res.Image, ic, ir, cell, g.tmux)
	if err != nil {
		fmt.Fprintf(w, "\x1b[%d;1H無法顯示：%v", top+1, err)
		return
	}
	fmt.Fprintf(w, "\x1b[%d;%dH%s", y, x, seq)
	b := res.Image.Bounds()
	fmt.Fprintf(w, "\x1b[%d;%dH\x1b[2m%d×%d\x1b[0m", rows, max(1, cols-12), b.Dx(), b.Dy())
}

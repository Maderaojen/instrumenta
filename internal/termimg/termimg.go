// Package termimg draws images in a terminal. It knows terminal protocols,
// not file formats: give it an image.Image and a box of character cells.
//
//   - iTerm2 inline images (iTerm2, WezTerm): real pixels, also over SSH
//   - Kitty graphics (kitty, Ghostty): real pixels
//   - half blocks: any terminal with 24-bit colour, two pixels per cell
//
// Inside tmux the pixel protocols are wrapped for passthrough, which needs
// `set -g allow-passthrough on` in tmux.
package termimg

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/sys/unix"
)

// Protocol is how images reach the terminal.
type Protocol int

const (
	Blocks Protocol = iota
	ITerm2
	Kitty
)

func (p Protocol) String() string {
	return [...]string{"色塊", "iTerm2", "Kitty"}[p]
}

// Detect picks the best protocol the terminal supports, from the
// environment. INSTRUMENTA_IMAGE=iterm2|kitty|blocks overrides it.
// LC_TERMINAL travels over SSH, so iTerm2 is recognised on remote hosts.
func Detect(env func(string) string) Protocol {
	switch strings.ToLower(env("INSTRUMENTA_IMAGE")) {
	case "iterm2":
		return ITerm2
	case "kitty":
		return Kitty
	case "blocks":
		return Blocks
	}
	switch {
	case env("TERM_PROGRAM") == "iTerm.app", env("LC_TERMINAL") == "iTerm2", env("TERM_PROGRAM") == "WezTerm":
		return ITerm2
	case env("KITTY_WINDOW_ID") != "", env("TERM") == "xterm-kitty", env("TERM_PROGRAM") == "ghostty":
		return Kitty
	}
	return Blocks
}

// Cell is the pixel size of one character cell.
type Cell struct{ W, H int }

// DefaultCell is assumed when the terminal does not report pixel sizes.
var DefaultCell = Cell{W: 10, H: 20}

// CellSize asks the terminal for its cell size in pixels.
func CellSize(fd int) Cell {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil || ws.Xpixel == 0 || ws.Ypixel == 0 || ws.Col == 0 || ws.Row == 0 {
		return DefaultCell
	}
	return Cell{W: int(ws.Xpixel) / int(ws.Col), H: int(ws.Ypixel) / int(ws.Row)}
}

// FitCells returns the largest cols×rows box, within maxCols×maxRows,
// that shows img with its shape kept.
func FitCells(img image.Image, maxCols, maxRows int, cell Cell) (cols, rows int) {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 || maxCols < 1 || maxRows < 1 {
		return 0, 0
	}
	// Image size in cells at one pixel per pixel, then scale to fit.
	w := float64(b.Dx()) / float64(cell.W)
	h := float64(b.Dy()) / float64(cell.H)
	scale := min(float64(maxCols)/w, float64(maxRows)/h)
	cols = max(1, min(maxCols, int(w*scale+0.5)))
	rows = max(1, min(maxRows, int(h*scale+0.5)))
	return cols, rows
}

// Render returns what to write at the cursor to draw img in cols×rows
// cells. The caller positions the cursor first.
func Render(p Protocol, img image.Image, cols, rows int, cell Cell, inTmux bool) (string, error) {
	var s string
	var err error
	switch p {
	case ITerm2:
		s, err = iterm2(img, cols, rows, cell)
	case Kitty:
		s, err = kitty(img, cols, rows, cell)
	default:
		return blocks(img, cols, rows), nil
	}
	if err != nil {
		return "", err
	}
	if inTmux {
		s = tmuxWrap(s)
	}
	return s, nil
}

// InTmux reports whether we run inside tmux.
func InTmux() bool { return os.Getenv("TMUX") != "" }

// Clear removes pixel images the terminal keeps apart from the text
// (Kitty); for the others clearing the screen is enough.
func Clear(p Protocol, inTmux bool) string {
	if p != Kitty {
		return ""
	}
	s := "\x1b_Ga=d,q=2\x1b\\"
	if inTmux {
		s = tmuxWrap(s)
	}
	return s
}

// scaleTo shrinks img to at most w×h pixels: no point sending more over
// SSH than the screen shows.
func scaleTo(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	if b.Dx() <= w && b.Dy() <= h {
		return img
	}
	s := min(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	nw, nh := max(1, int(float64(b.Dx())*s)), max(1, int(float64(b.Dy())*s))
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(out, out.Bounds(), img, b, draw.Src, nil)
	return out
}

// encode picks JPEG for opaque images (small over SSH) and PNG otherwise.
func encode(img image.Image) ([]byte, string, error) {
	var buf bytes.Buffer
	if opaque(img) {
		err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88})
		return buf.Bytes(), "jpeg", err
	}
	err := png.Encode(&buf, img)
	return buf.Bytes(), "png", err
}

func opaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

func iterm2(img image.Image, cols, rows int, cell Cell) (string, error) {
	data, _, err := encode(scaleTo(img, cols*cell.W, rows*cell.H))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=1;doNotMoveCursor=1:%s\a",
		len(data), cols, rows, base64.StdEncoding.EncodeToString(data)), nil
}

func kitty(img image.Image, cols, rows int, cell Cell) (string, error) {
	var buf bytes.Buffer
	// Kitty's direct transfer takes PNG (f=100) or raw pixels; PNG is smaller.
	if err := png.Encode(&buf, scaleTo(img, cols*cell.W, rows*cell.H)); err != nil {
		return "", err
	}
	enc := base64.StdEncoding.EncodeToString(buf.Bytes())
	var b strings.Builder
	const chunk = 4096
	for i := 0; i < len(enc); i += chunk {
		end := min(i+chunk, len(enc))
		more := 0
		if end < len(enc) {
			more = 1
		}
		if i == 0 {
			fmt.Fprintf(&b, "\x1b_Ga=T,f=100,q=2,C=1,c=%d,r=%d,m=%d;%s\x1b\\", cols, rows, more, enc[i:end])
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;%s\x1b\\", more, enc[i:end])
		}
	}
	return b.String(), nil
}

// blocks draws two pixels per cell with the upper half block: the top
// pixel is the foreground colour, the bottom one the background.
func blocks(img image.Image, cols, rows int) string {
	small := image.NewRGBA(image.Rect(0, 0, cols, rows*2))
	draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
	var b strings.Builder
	for y := 0; y < rows; y++ {
		if y > 0 {
			// Down one row and back to the first column of the picture, so
			// it can sit anywhere on the screen.
			fmt.Fprintf(&b, "\x1b[0m\x1b[1B\x1b[%dD", cols)
		}
		for x := 0; x < cols; x++ {
			// RGBA is premultiplied: a translucent pixel already reads as
			// itself on black.
			t, u := small.RGBAAt(x, 2*y), small.RGBAAt(x, 2*y+1)
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀", t.R, t.G, t.B, u.R, u.G, u.B)
		}
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// tmuxWrap passes a sequence through tmux to the outer terminal.
func tmuxWrap(s string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
}

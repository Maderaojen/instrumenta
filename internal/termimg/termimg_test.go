package termimg

import (
	"encoding/base64"
	"image"
	"image/color"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDetect(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want Protocol
	}{
		{map[string]string{"LC_TERMINAL": "iTerm2"}, ITerm2}, // over SSH from iTerm2
		{map[string]string{"TERM_PROGRAM": "iTerm.app"}, ITerm2},
		{map[string]string{"TERM": "xterm-kitty"}, Kitty},
		{map[string]string{"TERM_PROGRAM": "ghostty"}, Kitty},
		{map[string]string{"TERM": "xterm-256color"}, Blocks},
		{map[string]string{"LC_TERMINAL": "iTerm2", "INSTRUMENTA_IMAGE": "blocks"}, Blocks},
	}
	for _, c := range cases {
		if got := Detect(env(c.env)); got != c.want {
			t.Errorf("%v: %v, want %v", c.env, got, c.want)
		}
	}
}

func TestFitCells(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	c, r := FitCells(img, 100, 40, Cell{10, 20})
	// 4:3 picture with 1:2 cells: width-limited at 100 cols → 37.5 rows.
	if c != 100 || r != 38 {
		t.Errorf("landscape = %d×%d", c, r)
	}
	tall := image.NewRGBA(image.Rect(0, 0, 1000, 4000))
	c, r = FitCells(tall, 100, 40, Cell{10, 20})
	if r != 40 || c != 20 {
		t.Errorf("portrait = %d×%d", c, r)
	}
}

func solid(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{200, 100, 50, 255})
		}
	}
	return img
}

func TestITerm2(t *testing.T) {
	s, err := Render(ITerm2, solid(3000, 2000), 50, 20, Cell{10, 20}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "\x1b]1337;File=inline=1;") || !strings.Contains(s, "width=50;height=20") || !strings.HasSuffix(s, "\a") {
		t.Fatalf("sequence head %q", s[:60])
	}
	data, err := base64.StdEncoding.DecodeString(s[strings.Index(s, ":")+1 : len(s)-1])
	if err != nil || len(data) < 100 {
		t.Fatalf("payload: %v", err)
	}
	// Opaque pictures go as JPEG, scaled to the box (500×400 px at most).
	if data[0] != 0xFF || data[1] != 0xD8 {
		t.Error("not JPEG")
	}
	if len(data) > 200_000 {
		t.Errorf("payload %d bytes: not scaled down", len(data))
	}
}

func TestKittyChunks(t *testing.T) {
	s, err := Render(Kitty, solid(800, 600), 40, 15, Cell{10, 20}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "\x1b_Ga=T,f=100,") || !strings.Contains(s, "c=40,r=15") {
		t.Errorf("head %q", s[:40])
	}
	if !strings.Contains(s, "m=0;") {
		t.Error("last chunk not marked m=0")
	}
}

func TestBlocks(t *testing.T) {
	s, _ := Render(Blocks, solid(10, 10), 4, 3, Cell{}, false)
	if n := strings.Count(s, "▀"); n != 12 {
		t.Errorf("%d cells, want 12", n)
	}
	// Rows move down and back, never to column 1, so the picture can be centred.
	if strings.Contains(s, "\r") || strings.Count(s, "\x1b[1B\x1b[4D") != 2 {
		t.Error("rows not positioned relative to the picture")
	}
}

func TestTmuxWrap(t *testing.T) {
	s, _ := Render(ITerm2, solid(10, 10), 2, 1, Cell{10, 20}, true)
	if !strings.HasPrefix(s, "\x1bPtmux;\x1b\x1b]1337") || !strings.HasSuffix(s, "\x1b\\") {
		t.Errorf("tmux wrap: %q", s[:20])
	}
}

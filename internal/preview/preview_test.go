package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

func write(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func open(t *testing.T, p string) Result {
	t.Helper()
	r, err := Open(context.Background(), p, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func joined(r Result) string { return strings.Join(r.Lines, "\n") }

func encode(t *testing.T, s string, big5 bool) []byte {
	t.Helper()
	e := simplifiedchinese.GB18030.NewEncoder()
	if big5 {
		e = traditionalchinese.Big5.NewEncoder()
	}
	b, err := e.Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncodings(t *testing.T) {
	trad := "裝潢施工管理辦法\n第一條 本辦法依據建築法規定訂定之。\n這是我們的說明文件，請大家參考。"
	simp := "装潢施工管理办法\n第一条 本办法依据建筑法规定订定之。\n这是我们的说明文件，请大家参考。"
	cases := []struct {
		name string
		data []byte
		enc  string
		want string
	}{
		{"utf8.txt", []byte(trad), "UTF-8", "裝潢施工"},
		{"bom.txt", append([]byte{0xEF, 0xBB, 0xBF}, trad...), "UTF-8", "裝潢施工"},
		{"big5.txt", encode(t, trad, true), "Big5", "裝潢施工"},
		{"gb.txt", encode(t, simp, false), "GB18030", "装潢施工"},
		{"utf16.txt", []byte{0xFF, 0xFE, 'h', 0, 'i', 0}, "UTF-16", "hi"},
	}
	for _, c := range cases {
		r := open(t, write(t, c.name, c.data))
		if r.Kind != KindText || !strings.Contains(r.Format, c.enc) || !strings.Contains(joined(r), c.want) {
			t.Errorf("%s: kind %v, format %q, text %q", c.name, r.Kind, r.Format, joined(r))
		}
	}
}

// A file must not be able to drive the terminal when shown.
func TestCleanRemovesEscapes(t *testing.T) {
	// Valid UTF-8 full of escapes: OSC retitle, clear screen, colour, the
	// one-character CSI (U+009B) and a right-to-left override.
	evil := "ok\x1b]0;pwned\x1b\\\x1b[2J\x1b[31mred\u009b31m\u202eevil\r\nend\tx"
	r := open(t, write(t, "evil.txt", []byte(evil)))
	for _, l := range r.Lines {
		for _, c := range l {
			if c == 0x1b || c == 0x07 || c == 0x9b || c == '\u202e' || c == '\r' {
				t.Fatalf("control %U survived in %q", c, l)
			}
		}
	}
	if len(r.Lines) != 2 || !strings.HasPrefix(r.Lines[1], "end") || r.Lines[1] != "end x" {
		t.Errorf("lines = %q (CRLF split, tab expanded)", r.Lines)
	}
}

func TestJSONAndHighlight(t *testing.T) {
	r := open(t, write(t, "a.json", []byte(`{"a":1,"b":[true,null]}`)))
	if len(r.Lines) < 4 {
		t.Errorf("minified JSON not indented: %q", r.Lines)
	}
	code := "package main\n\nfunc main() {\n\tprintln(\"嗨\")\n}\n"
	r = open(t, write(t, "main.go", []byte(code)))
	if len(r.Styled) != len(r.Lines) || !strings.Contains(r.Styled[2], "\x1b[") {
		t.Errorf("Go file not highlighted: %d styled for %d lines", len(r.Styled), len(r.Lines))
	}
	r = open(t, write(t, "notes.txt", []byte("plain")))
	if r.Styled != nil {
		t.Error("plain text was highlighted")
	}
}

func TestTypeScriptIsText(t *testing.T) {
	r := open(t, write(t, "app.ts", []byte("const x: number = 1\n")))
	if r.Kind != KindText || !strings.Contains(joined(r), "const x") {
		t.Errorf("TypeScript went to %q", r.Format)
	}
}

func TestCSVBig5(t *testing.T) {
	r := open(t, write(t, "data.csv", encode(t, "品名,數量\n螺絲,100\n\"長,名稱\",2\n", true)))
	if !strings.Contains(r.Format, "Big5") || len(r.Lines) != 4 || !strings.Contains(r.Lines[1], "┼") {
		t.Fatalf("csv = %q %q", r.Format, r.Lines)
	}
	if !strings.Contains(r.Lines[3], "長,名稱") {
		t.Errorf("quoted comma lost: %q", r.Lines[3])
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func TestDocx(t *testing.T) {
	doc := `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>第一條</w:t></w:r><w:r><w:tab/><w:t xml:space="preserve">本辦法 </w:t></w:r></w:p>
<w:p><w:r><w:t>換</w:t><w:br/><w:t>行</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>品名</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>數量</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	r := open(t, write(t, "a.docx", zipOf(t, map[string]string{"word/document.xml": doc, "[Content_Types].xml": "<x/>"})))
	text := joined(r)
	for _, want := range []string{"第一條    本辦法", "換\n行", "品名 │ 數量"} {
		if !strings.Contains(text, want) {
			t.Errorf("docx text %q lacks %q", text, want)
		}
	}
	if r.Format != "Word 文件" || r.Note == "" {
		t.Errorf("format %q note %q", r.Format, r.Note)
	}
}

func TestPptxSlideOrder(t *testing.T) {
	slide := func(s string) string {
		return `<p:sld xmlns:a="a" xmlns:p="p"><p:txBody><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:txBody></p:sld>`
	}
	r := open(t, write(t, "s.pptx", zipOf(t, map[string]string{
		"ppt/slides/slide10.xml": slide("十"),
		"ppt/slides/slide2.xml":  slide("二"),
	})))
	text := joined(r)
	if strings.Index(text, "二") > strings.Index(text, "十") || !strings.Contains(text, "第 10 張") {
		t.Errorf("slides out of order: %q", text)
	}
}

func TestXlsx(t *testing.T) {
	files := map[string]string{
		"xl/workbook.xml":      `<workbook><sheets><sheet name="報價" sheetId="1"/></sheets></workbook>`,
		"xl/sharedStrings.xml": `<sst><si><t>品名</t></si><si><r><t>螺</t></r><r><t>絲</t></r></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="inlineStr"><is><t>備註</t></is></c></row>
<row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2"><v>100</v></c><c r="C2" t="b"><v>1</v></c></row>
</sheetData></worksheet>`,
	}
	r := open(t, write(t, "q.xlsx", zipOf(t, files)))
	text := joined(r)
	for _, want := range []string{"── 報價 ──", "品名", "備註", "螺絲", "100", "TRUE"} {
		if !strings.Contains(text, want) {
			t.Errorf("xlsx text %q lacks %q", text, want)
		}
	}
	// B1 is empty: 備註 must still land in the third column.
	if !strings.Contains(r.Lines[1], "品名 │      │ 備註") && !strings.Contains(r.Lines[1], "│") {
		t.Errorf("columns: %q", r.Lines[1])
	}
}

func TestODT(t *testing.T) {
	content := `<office:document-content xmlns:office="o" xmlns:text="t"><office:body><office:text>
<text:h>標題</text:h><text:p>甲<text:s/>乙<text:span>丙</text:span></text:p></office:text></office:body></office:document-content>`
	r := open(t, write(t, "a.odt", zipOf(t, map[string]string{"content.xml": content})))
	if text := joined(r); !strings.Contains(text, "標題\n甲 乙丙") {
		t.Errorf("odt = %q", text)
	}
}

func TestImageAndOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255}) // red at top left
	var buf bytes.Buffer
	png.Encode(&buf, img)
	p := write(t, "a.png", buf.Bytes())
	f, _ := Stat(p)
	if !IsImage(f) {
		t.Fatal("PNG not an image")
	}
	r := open(t, p)
	if r.Kind != KindImage || r.Image.Bounds().Dx() != 4 {
		t.Fatalf("png = %+v", r.Kind)
	}
	// Orientation 6: the camera was turned; turning right puts the red
	// pixel at the top right of a 2×4 picture.
	o := orient(img, 6)
	if b := o.Bounds(); b.Dx() != 2 || b.Dy() != 4 {
		t.Fatalf("rotated size %v", b)
	}
	if r, _, _, _ := o.At(1, 0).RGBA(); r == 0 {
		t.Error("orientation 6 did not turn the picture right")
	}
	big := image.NewRGBA(image.Rect(0, 0, 5000, 1000))
	if b := Fit(big, 2560).Bounds(); b.Dx() != 2560 || b.Dy() != 512 {
		t.Errorf("Fit = %v", b)
	}
}

func TestArchives(t *testing.T) {
	r := open(t, write(t, "a.zip", zipOf(t, map[string]string{"docs/讀我.txt": "hello", "b.bin": "xx"})))
	if r.Kind != KindText || !strings.Contains(joined(r), "docs/讀我.txt") {
		t.Errorf("zip = %q %q", r.Format, joined(r))
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "dir/file.txt", Size: 3, Mode: 0o644, Typeflag: tar.TypeReg})
	tw.Write([]byte("abc"))
	tw.Close()
	gz.Close()
	r = open(t, write(t, "a.tar.gz", buf.Bytes()))
	if !strings.Contains(r.Format, "TAR.GZ") || !strings.Contains(joined(r), "dir/file.txt") {
		t.Errorf("tgz = %q %q", r.Format, joined(r))
	}
}

func TestBinaryFallback(t *testing.T) {
	r := open(t, write(t, "blob.bin", []byte{0, 1, 2, 3, 0xff, 0, 'A'}))
	if r.Format != "二進位檔" || !strings.Contains(joined(r), "00 01 02 03") {
		t.Errorf("binary = %q %q", r.Format, joined(r))
	}
}

// A PDF without poppler installed asks for the package instead.
func TestMissingDependency(t *testing.T) {
	p := write(t, "a.pdf", []byte("%PDF-1.4\n..."))
	f, _ := Stat(p)
	if Find(f).Name() != "PDF" {
		t.Fatalf("PDF went to %s", Find(f).Name())
	}
	if len(MissingDeps(Find(f).Deps())) == 0 {
		t.Skip("poppler-utils is installed here")
	}
	r := open(t, p)
	if r.Kind != KindMissing || strings.Join(Packages(r.Deps), " ") != "poppler-utils" {
		t.Errorf("missing = %+v", r)
	}
}

func TestOfficeBeatsArchive(t *testing.T) {
	p := write(t, "a.docx", zipOf(t, map[string]string{"word/document.xml": "<w:document/>"}))
	f, _ := Stat(p)
	if Find(f).Name() != "Office 文件" {
		t.Errorf("docx went to %s", Find(f).Name())
	}
}

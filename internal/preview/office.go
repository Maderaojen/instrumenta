package preview

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// officePreviewer reads the text of Office Open XML (docx, pptx, xlsx) and
// OpenDocument (odt, odp, ods) files. Both are zip archives of XML, so no
// outside program is needed. Layout, pictures and styles are not shown.
type officePreviewer struct{}

func (officePreviewer) Name() string { return "Office 文件" }
func (officePreviewer) Deps() []Dep  { return nil }

func (officePreviewer) Match(f File) bool {
	return bytes.HasPrefix(f.Head, []byte("PK\x03\x04")) &&
		hasExt(f, ".docx", ".docm", ".pptx", ".pptm", ".xlsx", ".xlsm", ".odt", ".odp", ".ods")
}

func (officePreviewer) Preview(_ context.Context, f File, lim Limits) (Result, error) {
	zr, err := zip.OpenReader(f.Path)
	if err != nil {
		return Result{}, fmt.Errorf("不是有效的 Office 檔案：%w", err)
	}
	defer zr.Close()
	var lines []string
	var format string
	switch f.Ext {
	case ".docx", ".docm":
		format = "Word 文件"
		lines, err = wordText(&zr.Reader, lim)
	case ".pptx", ".pptm":
		format = "PowerPoint 簡報"
		lines, err = slidesText(&zr.Reader, lim)
	case ".xlsx", ".xlsm":
		format = "Excel 試算表"
		lines, err = sheetText(&zr.Reader, lim)
	default:
		format = map[string]string{".odt": "OpenDocument 文件", ".odp": "OpenDocument 簡報", ".ods": "OpenDocument 試算表"}[f.Ext]
		lines, err = odfText(&zr.Reader, lim)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{
		Kind:   KindText,
		Format: format,
		Lines:  lines,
		Note:   "只顯示文字；排版、圖片和格式要用 Office 開啟才看得到",
		Info:   []string{"行數\t" + itoa(len(lines))},
	}, nil
}

// zipFile reads one member of a zip, at most lim bytes (zip bombs).
func zipFile(zr *zip.Reader, name string, lim int64) ([]byte, error) {
	for _, zf := range zr.File {
		if zf.Name == name {
			rc, err := zf.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, lim))
		}
	}
	return nil, fmt.Errorf("找不到 %s", name)
}

// xmlText walks XML and builds lines of text. Callbacks get the local
// element name: text comes from elements in textEl, a line ends after
// elements in lineEl, and other effects come from special.
type xmlWalk struct {
	textEl  map[string]bool   // character data inside these is text
	lineEl  map[string]bool   // a line ends after these
	cellEl  string            // table cell: its content stays on one line
	rowEl   string            // table row: ends a line
	inline  map[string]string // empty elements that stand for text: tab, break
	b       strings.Builder
	lines   []string
	inCell  int
	inText  int
	pending bool
}

func (w *xmlWalk) flush() {
	w.lines = append(w.lines, Clean(strings.TrimRight(w.b.String(), " ")))
	w.b.Reset()
}

// trim drops a trailing suffix (and spaces) from the line being built.
func (w *xmlWalk) trim(suffix string) {
	s := strings.TrimRight(w.b.String(), " ")
	s = strings.TrimSuffix(s, strings.TrimSpace(suffix))
	s = strings.TrimRight(s, " ")
	w.b.Reset()
	w.b.WriteString(s)
}

func (w *xmlWalk) run(data []byte) ([]string, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML 無法解析：%w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if w.textEl[name] {
				w.inText++
			}
			if name == w.cellEl {
				w.inCell++
			}
			if s, ok := w.inline[name]; ok {
				if s == "\n" && w.inCell == 0 {
					w.flush()
				} else {
					w.b.WriteString(strings.ReplaceAll(s, "\n", " "))
				}
			}
		case xml.EndElement:
			name := t.Name.Local
			if w.textEl[name] {
				w.inText--
			}
			switch {
			case name == w.cellEl:
				w.inCell--
				w.trim(" ")
				w.b.WriteString(" │ ")
			case name == w.rowEl:
				w.trim(" │ ")
				w.flush()
			case w.lineEl[name]:
				if w.inCell > 0 {
					w.b.WriteString(" ")
				} else {
					w.flush()
				}
			}
		case xml.CharData:
			if w.inText > 0 {
				w.b.Write(t)
			}
		}
	}
	if w.b.Len() > 0 {
		w.flush()
	}
	return squeezeBlank(w.lines), nil
}

// squeezeBlank keeps at most one blank line in a row.
func squeezeBlank(lines []string) []string {
	out := lines[:0]
	blank := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			if blank {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, l)
	}
	return out
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func wordText(zr *zip.Reader, lim Limits) ([]string, error) {
	data, err := zipFile(zr, "word/document.xml", lim.Unzipped)
	if err != nil {
		return nil, err
	}
	w := &xmlWalk{
		textEl: set("t"),
		lineEl: set("p"),
		cellEl: "tc",
		rowEl:  "tr",
		inline: map[string]string{"tab": "    ", "br": "\n", "cr": "\n"},
	}
	return w.run(data)
}

var slideNum = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

func slidesText(zr *zip.Reader, lim Limits) ([]string, error) {
	type slide struct {
		n    int
		name string
	}
	var slides []slide
	for _, zf := range zr.File {
		if m := slideNum.FindStringSubmatch(zf.Name); m != nil {
			n, _ := strconv.Atoi(m[1])
			slides = append(slides, slide{n, zf.Name})
		}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].n < slides[j].n })
	var out []string
	for _, s := range slides {
		data, err := zipFile(zr, s.name, lim.Unzipped)
		if err != nil {
			return nil, err
		}
		w := &xmlWalk{textEl: set("t"), lineEl: set("p"), inline: map[string]string{"br": "\n", "tab": "    "}}
		lines, err := w.run(data)
		if err != nil {
			return nil, err
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, fmt.Sprintf("── 第 %d 張投影片 ──", s.n))
		out = append(out, lines...)
	}
	return out, nil
}

// --- Excel -------------------------------------------------------------------

var sheetNum = regexp.MustCompile(`^xl/worksheets/sheet(\d+)\.xml$`)

func sheetText(zr *zip.Reader, lim Limits) ([]string, error) {
	shared, _ := sharedStrings(zr, lim)
	names := sheetNames(zr, lim)
	type sheet struct {
		n    int
		name string
	}
	var sheets []sheet
	for _, zf := range zr.File {
		if m := sheetNum.FindStringSubmatch(zf.Name); m != nil {
			n, _ := strconv.Atoi(m[1])
			sheets = append(sheets, sheet{n, zf.Name})
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return sheets[i].n < sheets[j].n })
	var out []string
	for i, s := range sheets {
		data, err := zipFile(zr, s.name, lim.Unzipped)
		if err != nil {
			return nil, err
		}
		rows, err := sheetRows(data, shared, 5000)
		if err != nil {
			return nil, err
		}
		title := fmt.Sprintf("工作表 %d", s.n)
		if i < len(names) {
			title = Clean(names[i])
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, "── "+title+" ──")
		if len(rows) == 0 {
			out = append(out, "（空的）")
			continue
		}
		out = append(out, RenderTable(rows, lim.Columns, false)...)
	}
	return out, nil
}

func sharedStrings(zr *zip.Reader, lim Limits) ([]string, error) {
	data, err := zipFile(zr, "xl/sharedStrings.xml", lim.Unzipped)
	if err != nil {
		return nil, err
	}
	var out []string
	d := xml.NewDecoder(bytes.NewReader(data))
	var b strings.Builder
	inT := false
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "si" {
				b.Reset()
			}
			inT = t.Name.Local == "t"
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			}
			if t.Name.Local == "si" {
				out = append(out, b.String())
			}
		case xml.CharData:
			if inT {
				b.Write(t)
			}
		}
	}
	return out, nil
}

func sheetNames(zr *zip.Reader, lim Limits) []string {
	data, err := zipFile(zr, "xl/workbook.xml", lim.Unzipped)
	if err != nil {
		return nil
	}
	var names []string
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "sheet" {
			for _, a := range t.Attr {
				if a.Name.Local == "name" {
					names = append(names, a.Value)
				}
			}
		}
	}
	return names
}

// colIndex turns "AB12" into column 27 (zero-based).
func colIndex(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A'+1)
	}
	return n - 1
}

func sheetRows(data []byte, shared []string, maxRows int) ([][]string, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	var rows [][]string
	var row []string
	var cellType, cellRef string
	var val strings.Builder
	inV := false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row = nil
			case "c":
				cellType, cellRef = "", ""
				val.Reset()
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						cellRef = a.Value
					}
				}
			case "v", "t":
				inV = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inV = false
			case "c":
				v := val.String()
				if cellType == "s" {
					if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < len(shared) {
						v = shared[i]
					}
				}
				if cellType == "b" {
					v = map[string]string{"1": "TRUE", "0": "FALSE"}[v]
				}
				col := colIndex(cellRef)
				if col < 0 {
					col = len(row)
				}
				for len(row) < col {
					row = append(row, "")
				}
				if col < 200 {
					row = append(row[:col], Clean(v))
				}
			case "row":
				rows = append(rows, row)
				if len(rows) >= maxRows {
					return rows, nil
				}
			}
		case xml.CharData:
			if inV {
				val.Write(t)
			}
		}
	}
	// Drop trailing empty rows.
	for len(rows) > 0 && len(strings.Join(rows[len(rows)-1], "")) == 0 {
		rows = rows[:len(rows)-1]
	}
	return rows, nil
}

// --- OpenDocument ------------------------------------------------------------

func odfText(zr *zip.Reader, lim Limits) ([]string, error) {
	data, err := zipFile(zr, "content.xml", lim.Unzipped)
	if err != nil {
		return nil, err
	}
	w := &xmlWalk{
		textEl: set("p", "h", "span", "a"),
		lineEl: set("p", "h"),
		cellEl: "table-cell",
		rowEl:  "table-row",
		inline: map[string]string{"s": " ", "tab": "    ", "line-break": "\n"},
	}
	return w.run(data)
}

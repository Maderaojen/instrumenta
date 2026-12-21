package preview

import (
	"bytes"
	"context"
	"encoding/csv"
	"strings"

	"github.com/mattn/go-runewidth"
)

// tablePreviewer lines up CSV and TSV files as a table.
type tablePreviewer struct{}

func (tablePreviewer) Name() string { return "表格" }
func (tablePreviewer) Deps() []Dep  { return nil }
func (tablePreviewer) Match(f File) bool {
	return hasExt(f, ".csv", ".tsv") && LooksText(f.Head)
}

func (tablePreviewer) Preview(ctx context.Context, f File, lim Limits) (Result, error) {
	raw, cut, err := readHead(f.Path, lim.TextBytes)
	if err != nil {
		return Result{}, err
	}
	text, enc := Decode(raw)
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if f.Ext == ".tsv" {
		r.Comma = '\t'
	}
	var rows [][]string
	for len(rows) < 5000 {
		rec, err := r.Read()
		if err != nil {
			break
		}
		for i := range rec {
			rec[i] = Clean(rec[i])
		}
		rows = append(rows, rec)
	}
	if len(rows) == 0 {
		// Not really a table: show it as text instead.
		return textPreviewer{}.Preview(ctx, f, lim)
	}
	res := Result{
		Kind:      KindText,
		Format:    "表格（" + enc + "）",
		Lines:     RenderTable(rows, lim.Columns, true),
		Truncated: cut || len(rows) >= 5000,
		Info:      []string{"編碼\t" + enc, "列數\t" + itoa(len(rows))},
	}
	if res.Truncated {
		res.Note = "只顯示前 " + itoa(len(rows)) + " 列"
	}
	return res, nil
}

// RenderTable lines up rows in columns no wider than maxCol cells, with a
// rule under the first row when header is set.
func RenderTable(rows [][]string, maxCol int, header bool) []string {
	var widths []int
	for _, row := range rows {
		for i, c := range row {
			w := runewidth.StringWidth(c)
			if w > maxCol {
				w = maxCol
			}
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			if w > widths[i] {
				widths[i] = w
			}
		}
	}
	out := make([]string, 0, len(rows)+1)
	for r, row := range rows {
		var b bytes.Buffer
		for i := range widths {
			c := ""
			if i < len(row) {
				c = strings.ReplaceAll(row[i], "\n", " ")
			}
			if runewidth.StringWidth(c) > widths[i] {
				c = runewidth.Truncate(c, widths[i], "…")
			}
			if i > 0 {
				b.WriteString(" │ ")
			}
			b.WriteString(c)
			if i < len(widths)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-runewidth.StringWidth(c)))
			}
		}
		out = append(out, strings.TrimRight(b.String(), " "))
		if r == 0 && header && len(rows) > 1 {
			var rule []string
			for _, w := range widths {
				rule = append(rule, strings.Repeat("─", w))
			}
			out = append(out, strings.Join(rule, "─┼─"))
		}
	}
	return out
}

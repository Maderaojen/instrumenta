package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	xunicode "golang.org/x/text/encoding/unicode"
)

// textPreviewer shows anything that reads as text, in its own encoding.
type textPreviewer struct{}

func (textPreviewer) Name() string { return "文字" }
func (textPreviewer) Deps() []Dep  { return nil }

func (textPreviewer) Match(f File) bool { return f.Size == 0 || LooksText(f.Head) }

func (textPreviewer) Preview(_ context.Context, f File, lim Limits) (Result, error) {
	raw, cut, err := readHead(f.Path, lim.TextBytes)
	if err != nil {
		return Result{}, err
	}
	text, enc := Decode(raw)
	if f.Ext == ".json" && !cut {
		text = prettyJSON(text)
	}
	lines := SplitLines(text)
	r := Result{Kind: KindText, Format: "文字（" + enc + "）", Lines: lines, Truncated: cut}
	if cut {
		r.Note = "檔案很大，只顯示前 " + humanSize(lim.TextBytes)
	}
	r.Styled = Highlight(f.Name, lines)
	r.Info = []string{"編碼\t" + enc, "行數\t" + itoa(len(lines))}
	return r, nil
}

// LooksText reports whether bytes read as text in some encoding: no NUL
// bytes and few control characters.
func LooksText(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	// UTF-16 has NULs but a BOM tells it apart.
	if bytes.HasPrefix(b, []byte{0xFF, 0xFE}) || bytes.HasPrefix(b, []byte{0xFE, 0xFF}) {
		return true
	}
	ctl := 0
	for _, c := range b {
		switch {
		case c == 0:
			return false
		case c < 32 && c != '\n' && c != '\r' && c != '\t' && c != '\f' && c != 0x1b:
			ctl++
		}
	}
	return ctl*100 < len(b) // under 1%
}

// Decode turns bytes into text, guessing the encoding: a BOM, else UTF-8,
// else whichever of Big5 and GB18030 decodes with fewer errors, else
// Windows-1252. Files from Taiwanese Windows machines are often Big5.
func Decode(b []byte) (string, string) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return string(b[3:]), "UTF-8"
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return decodeWith(xunicode.UTF16(xunicode.LittleEndian, xunicode.UseBOM), b), "UTF-16"
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return decodeWith(xunicode.UTF16(xunicode.BigEndian, xunicode.UseBOM), b), "UTF-16"
	}
	// A read that stopped mid-character is still UTF-8.
	trimmed := b
	for i := 0; i < 3 && len(trimmed) > 0 && !utf8.Valid(trimmed); i++ {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if utf8.Valid(trimmed) {
		return string(trimmed), "UTF-8"
	}
	// Both CJK encodings accept most byte pairs, so errors alone do not
	// tell them apart; the common characters of each script do. A wrong
	// guess gives rare characters.
	big5 := decodeWith(traditionalchinese.Big5, b)
	gb := decodeWith(simplifiedchinese.GB18030, b)
	okB := strings.Count(big5, "\uFFFD")*50 < len(b)
	okG := strings.Count(gb, "\uFFFD")*50 < len(b)
	sb, sg := commonScore(big5, tradCommon), commonScore(gb, simpCommon)
	switch {
	case okB && (!okG || sb >= sg) && sb > 0:
		return big5, "Big5"
	case okG && sg > 0:
		return gb, "GB18030"
	case okB:
		return big5, "Big5"
	}
	return decodeWith(charmap.Windows1252, b), "Windows-1252"
}

func decodeWith(e encoding.Encoding, b []byte) string {
	out, err := e.NewDecoder().Bytes(b)
	if err != nil {
		return string(b)
	}
	return string(out)
}

// The most common characters of written Chinese, traditional and simplified.
var (
	tradCommon = runeSet("的一是不了人我在有他這中大來上個們到說時要就出會可也你對生能而子那得於著下自之年過發後作裡用道行所然家種事成方多經麼去法學如都同現當沒動面起看定天分還進好小部其些主樣理心本前開但因只從想實日者意無力與長把機十民第公此已工使情明性知全三又關點正業外將兩高間由問很最重並物手應向頭文體請謝們錢")
	simpCommon = runeSet("的一是不了人我在有他这中大来上个们到说时要就出会可也你对生能而子那得于着下自之年过发后作里用道行所然家种事成方多经么去法学如都同现当没动面起看定天分还进好小部其些主样理心本前开但因只从想实日者意无力与长把机十民第公此已工使情明性知全三又关点正业外将两高间由问很最重并物手应向头文体请谢们钱")
)

func runeSet(s string) map[rune]bool {
	m := map[rune]bool{}
	for _, r := range s {
		m[r] = true
	}
	return m
}

func commonScore(s string, set map[rune]bool) int {
	n := 0
	for _, r := range s {
		if set[r] {
			n++
		}
	}
	return n
}

// SplitLines splits text into lines with Clean applied and tabs expanded.
func SplitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{}
	}
	raw := strings.Split(s, "\n")
	for i, l := range raw {
		raw[i] = Clean(expandTabs(l, 4))
	}
	return raw
}

// Clean removes characters a terminal would act on rather than show: ESC
// and the other C0 and C1 controls. A file could otherwise move the cursor,
// change colours or retitle the window when previewed.
func Clean(s string) string {
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if isControl(r) {
			return '�'
		}
		return r
	}, s)
}

func isControl(r rune) bool {
	return (r < 32 && r != '\t') || r == 0x7f || (r >= 0x80 && r < 0xa0) ||
		r == '\u2028' || r == '\u2029' || (unicode.Is(unicode.Cf, r) && r != '\u200d')
}

func expandTabs(s string, w int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := w - col%w
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

func prettyJSON(s string) string {
	if strings.Count(s, "\n") > 2 || !json.Valid([]byte(s)) {
		return s
	}
	var out bytes.Buffer
	if json.Indent(&out, []byte(s), "", "  ") != nil {
		return s
	}
	return out.String()
}

// Highlight colours lines when the file name names a language chroma
// knows. It returns nil for plain text or when the file is too long to be
// worth it.
func Highlight(name string, lines []string) []string {
	if len(lines) == 0 || len(lines) > 20000 {
		return nil
	}
	lexer := lexers.Match(name)
	if lexer == nil || lexer.Config().Name == "plaintext" {
		return nil
	}
	lexer = chroma.Coalesce(lexer)
	it, err := lexer.Tokenise(nil, strings.Join(lines, "\n")+"\n")
	if err != nil {
		return nil
	}
	f := formatters.Get("terminal16m")
	style := styles.Get("monokai")
	out := make([]string, 0, len(lines))
	for _, toks := range chroma.SplitTokensIntoLines(it.Tokens()) {
		var b bytes.Buffer
		if f.Format(&b, style, chroma.Literator(toks...)) != nil {
			return nil
		}
		out = append(out, strings.TrimRight(b.String(), "\n"))
	}
	if len(out) < len(lines) {
		return nil
	}
	return out[:len(lines)]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

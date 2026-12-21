package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

// runTool runs an outside program for a preview, with a time limit, and
// returns its output capped at limit bytes.
func runTool(ctx context.Context, limit int64, name string, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sys.Resolve(name), args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &capped{w: &out, left: limit}
	cmd.Stderr = &capped{w: &errb, left: 4096}
	err := cmd.Run()
	cut := int64(out.Len()) >= limit
	if err != nil && !cut {
		msg := strings.TrimSpace(errb.String())
		if ctx.Err() != nil {
			msg = "超過 30 秒"
		}
		return nil, false, fmt.Errorf("%s：%v %s", name, err, msg)
	}
	return out.Bytes(), cut, nil
}

// capped stops writing after left bytes but keeps the command running.
type capped struct {
	w    *bytes.Buffer
	left int64
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if c.left <= 0 {
		return n, nil
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	c.w.Write(p)
	c.left -= int64(len(p))
	return n, nil
}

// pdfPreviewer shows a PDF's text with poppler's pdftotext.
type pdfPreviewer struct{}

func (pdfPreviewer) Name() string      { return "PDF" }
func (pdfPreviewer) Match(f File) bool { return bytes.HasPrefix(f.Head, []byte("%PDF-")) }
func (pdfPreviewer) Deps() []Dep {
	return []Dep{{Program: "pdftotext", Package: "poppler-utils"}, {Program: "pdfinfo", Package: "poppler-utils"}}
}

func (pdfPreviewer) Preview(ctx context.Context, f File, lim Limits) (Result, error) {
	var info []string
	if out, _, err := runTool(ctx, 64<<10, "pdfinfo", f.Path); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			k, v, ok := strings.Cut(l, ":")
			v = strings.TrimSpace(v)
			if !ok || v == "" {
				continue
			}
			label := map[string]string{"Title": "標題", "Author": "作者", "Pages": "頁數", "Creator": "建立工具", "Page size": "頁面大小"}[k]
			if label != "" {
				info = append(info, label+"\t"+Clean(v))
			}
		}
	}
	out, cut, err := runTool(ctx, lim.TextBytes, "pdftotext", "-layout", "-enc", "UTF-8", f.Path, "-")
	if err != nil {
		return Result{}, err
	}
	// pdftotext marks page breaks with form feeds.
	text := strings.ReplaceAll(string(out), "\f", "\n── 下一頁 ──\n")
	lines := squeezeBlank(SplitLines(text))
	r := Result{Kind: KindText, Format: "PDF", Lines: lines, Info: info, Truncated: cut,
		Note: "只顯示文字；圖片和排版要用 PDF 閱讀器才看得到"}
	if strings.TrimSpace(text) == "" {
		r.Note = "這份 PDF 沒有文字（可能是掃描的圖片）"
	}
	return r, nil
}

// docPreviewer shows the text of old binary Word files with antiword.
type docPreviewer struct{}

func (docPreviewer) Name() string { return "Word 97–2003 文件" }
func (docPreviewer) Deps() []Dep  { return []Dep{{Program: "antiword", Package: "antiword"}} }
func (docPreviewer) Match(f File) bool {
	// The OLE2 compound file signature, with the .doc name.
	return f.Ext == ".doc" && bytes.HasPrefix(f.Head, []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"))
}

func (docPreviewer) Preview(ctx context.Context, f File, lim Limits) (Result, error) {
	out, cut, err := runTool(ctx, lim.TextBytes, "antiword", "-m", "UTF-8.txt", "-w", "0", f.Path)
	if err != nil {
		return Result{}, err
	}
	return Result{Kind: KindText, Format: "Word 97–2003 文件", Lines: squeezeBlank(SplitLines(string(out))), Truncated: cut,
		Note: "只顯示文字；排版和圖片要用 Word 開啟才看得到"}, nil
}

// mediaPreviewer describes audio and video with ffprobe: length,
// resolution, codecs. Playing them is out of a terminal's reach.
type mediaPreviewer struct{}

func (mediaPreviewer) Name() string { return "影音" }
func (mediaPreviewer) Deps() []Dep  { return []Dep{{Program: "ffprobe", Package: "ffmpeg"}} }
func (mediaPreviewer) Match(f File) bool {
	// .ts is also TypeScript: an MPEG transport stream is binary.
	if f.Ext == ".ts" && LooksText(f.Head) {
		return false
	}
	return hasExt(f, ".mp4", ".m4v", ".mov", ".mkv", ".avi", ".wmv", ".webm", ".flv", ".ts", ".m2ts",
		".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus", ".wma")
}

func (mediaPreviewer) Preview(ctx context.Context, f File, _ Limits) (Result, error) {
	out, _, err := runTool(ctx, 1<<20, "ffprobe", "-v", "error", "-print_format", "json", "-show_format", "-show_streams", f.Path)
	if err != nil {
		return Result{}, err
	}
	var probe struct {
		Format struct {
			FormatLongName string            `json:"format_long_name"`
			Duration       string            `json:"duration"`
			BitRate        string            `json:"bit_rate"`
			Tags           map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			CodecType     string            `json:"codec_type"`
			CodecLongName string            `json:"codec_long_name"`
			Width         int               `json:"width"`
			Height        int               `json:"height"`
			FrameRate     string            `json:"avg_frame_rate"`
			Channels      int               `json:"channels"`
			SampleRate    string            `json:"sample_rate"`
			Tags          map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		return Result{}, err
	}
	info := []string{"格式\t" + Clean(probe.Format.FormatLongName)}
	if d, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil {
		info = append(info, "長度\t"+(time.Duration(d)*time.Second).Round(time.Second).String())
	}
	if br, err := strconv.Atoi(probe.Format.BitRate); err == nil && br > 0 {
		info = append(info, fmt.Sprintf("位元率\t%d kb/s", br/1000))
	}
	for _, k := range []string{"title", "artist", "album", "creation_time"} {
		if v := probe.Format.Tags[k]; v != "" {
			label := map[string]string{"title": "標題", "artist": "演出者", "album": "專輯", "creation_time": "建立時間"}[k]
			info = append(info, label+"\t"+Clean(v))
		}
	}
	for _, s := range probe.Streams {
		lang := s.Tags["language"]
		switch s.CodecType {
		case "video":
			fps := ""
			if a, b, ok := strings.Cut(s.FrameRate, "/"); ok {
				n, _ := strconv.ParseFloat(a, 64)
				d, _ := strconv.ParseFloat(b, 64)
				if d > 0 && n > 0 {
					fps = fmt.Sprintf("，%.3g fps", n/d)
				}
			}
			info = append(info, fmt.Sprintf("影像\t%d × %d%s，%s", s.Width, s.Height, fps, Clean(s.CodecLongName)))
		case "audio":
			info = append(info, fmt.Sprintf("聲音\t%s，%d 聲道，%s Hz %s", Clean(s.CodecLongName), s.Channels, s.SampleRate, Clean(lang)))
		case "subtitle":
			info = append(info, "字幕\t"+Clean(s.CodecLongName+" "+lang))
		}
	}
	return Result{Kind: KindInfo, Format: "影音", Info: info, Note: "終端機無法播放影音，這裡只顯示檔案資訊"}, nil
}

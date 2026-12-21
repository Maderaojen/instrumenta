package preview

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif" // decoders register themselves
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/oov/psd"
	"github.com/rwcarlsen/goexif/exif"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/Maderaojen/instrumenta/internal/sys"
)

// imagePreviewer decodes the common image formats in Go.
type imagePreviewer struct{}

func (imagePreviewer) Name() string { return "圖片" }
func (imagePreviewer) Deps() []Dep  { return nil }

var imageMagic = []struct {
	magic  string
	format string
}{
	{"\xFF\xD8\xFF", "JPEG"},
	{"\x89PNG\r\n\x1a\n", "PNG"},
	{"GIF87a", "GIF"},
	{"GIF89a", "GIF"},
	{"BM", "BMP"},
	{"II*\x00", "TIFF"},
	{"MM\x00*", "TIFF"},
}

func imageFormat(head []byte) string {
	for _, m := range imageMagic {
		if bytes.HasPrefix(head, []byte(m.magic)) {
			return m.format
		}
	}
	if len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return "WebP"
	}
	return ""
}

func (imagePreviewer) Match(f File) bool { return imageFormat(f.Head) != "" }

func (imagePreviewer) Preview(_ context.Context, f File, lim Limits) (Result, error) {
	fh, err := os.Open(f.Path)
	if err != nil {
		return Result{}, err
	}
	defer fh.Close()
	cfg, format, err := image.DecodeConfig(fh)
	if err != nil {
		return Result{}, fmt.Errorf("圖片格式無法辨識：%w", err)
	}
	if cfg.Width*cfg.Height > lim.ImagePixels {
		return Result{}, fmt.Errorf("圖片太大（%d×%d）", cfg.Width, cfg.Height)
	}
	if _, err := fh.Seek(0, 0); err != nil {
		return Result{}, err
	}
	img, _, err := image.Decode(fh)
	if err != nil {
		return Result{}, err
	}
	info := []string{"尺寸\t" + fmt.Sprintf("%d × %d", cfg.Width, cfg.Height)}
	// A terminal never shows more than a few thousand pixels: shrink first,
	// so turning a 12-megapixel photo upright stays quick.
	img = Fit(img, lim.ImageEdge)
	if format == "jpeg" || format == "tiff" {
		if x, err := readExif(f.Path); err == nil {
			img = orient(img, x.orientation)
			info = append(info, x.info...)
		}
	}
	return Result{Kind: KindImage, Format: imageFormat(f.Head) + " 圖片", Image: img, Info: info}, nil
}

type exifData struct {
	orientation int
	info        []string
}

func readExif(path string) (exifData, error) {
	fh, err := os.Open(path)
	if err != nil {
		return exifData{}, err
	}
	defer fh.Close()
	x, err := exif.Decode(fh)
	if err != nil {
		return exifData{}, err
	}
	var d exifData
	if tag, err := x.Get(exif.Orientation); err == nil {
		if v, err := tag.Int(0); err == nil {
			d.orientation = v
		}
	}
	if t, err := x.DateTime(); err == nil {
		d.info = append(d.info, "拍攝時間\t"+t.Format("2006-01-02 15:04:05"))
	}
	make_, model := exifString(x, exif.Make), exifString(x, exif.Model)
	if make_ != "" || model != "" {
		d.info = append(d.info, "相機\t"+Clean(make_+" "+model))
	}
	if lat, long, err := x.LatLong(); err == nil {
		d.info = append(d.info, fmt.Sprintf("位置\t%.5f, %.5f", lat, long))
	}
	return d, nil
}

func exifString(x *exif.Exif, f exif.FieldName) string {
	tag, err := x.Get(f)
	if err != nil {
		return ""
	}
	s, err := tag.StringVal()
	if err != nil {
		return ""
	}
	return s
}

// orient turns an image upright according to its EXIF orientation (1–8),
// as phones store photos sideways and leave the turning to the viewer.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2: // mirrored
				nx, ny = w-1-x, y
			case 3: // upside down
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6: // turned left: turn right
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8: // turned right: turn left
				nx, ny = y, w-1-x
			}
			out.Set(nx, ny, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

// Fit shrinks img so neither side exceeds edge pixels, keeping its shape.
func Fit(img image.Image, edge int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if edge <= 0 || (w <= edge && h <= edge) {
		return img
	}
	if w >= h {
		h, w = max(1, h*edge/w), edge
	} else {
		w, h = max(1, w*edge/h), edge
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(out, out.Bounds(), img, b, draw.Src, nil)
	return out
}

// psdPreviewer shows the flattened picture a Photoshop file stores.
type psdPreviewer struct{}

func (psdPreviewer) Name() string      { return "Photoshop" }
func (psdPreviewer) Deps() []Dep       { return nil }
func (psdPreviewer) Match(f File) bool { return bytes.HasPrefix(f.Head, []byte("8BPS")) }

func (psdPreviewer) Preview(_ context.Context, f File, lim Limits) (Result, error) {
	fh, err := os.Open(f.Path)
	if err != nil {
		return Result{}, err
	}
	defer fh.Close()
	// Layers are skipped: only the composite image is needed.
	img, _, err := psd.Decode(fh, &psd.DecodeOptions{SkipLayerImage: true})
	if err != nil {
		return Result{}, err
	}
	b := img.Picker.Bounds()
	if b.Dx()*b.Dy() > lim.ImagePixels {
		return Result{}, fmt.Errorf("圖片太大（%d×%d）", b.Dx(), b.Dy())
	}
	return Result{
		Kind:   KindImage,
		Format: "Photoshop 圖檔",
		Image:  Fit(img.Picker, lim.ImageEdge),
		Note:   "顯示合併所有圖層後的樣子",
		Info:   []string{"尺寸\t" + fmt.Sprintf("%d × %d", b.Dx(), b.Dy()), "圖層\t" + itoa(len(img.Layer))},
	}, nil
}

// heicPreviewer converts iPhone photos with libheif's heif-convert.
type heicPreviewer struct{}

func (heicPreviewer) Name() string { return "HEIC 照片" }
func (heicPreviewer) Deps() []Dep {
	return []Dep{{Program: "heif-convert", Package: "libheif-examples"}}
}

func (heicPreviewer) Match(f File) bool {
	if len(f.Head) < 12 || string(f.Head[4:8]) != "ftyp" {
		return false
	}
	brand := string(f.Head[8:12])
	return brand == "heic" || brand == "heix" || brand == "mif1" || brand == "msf1" || brand == "hevc" || brand == "avif"
}

func (h heicPreviewer) Preview(ctx context.Context, f File, lim Limits) (Result, error) {
	dir, err := os.MkdirTemp("", "instrumenta-heic-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "preview.jpg")
	cmd := exec.CommandContext(ctx, sys.Resolve("heif-convert"), "-q", "85", f.Path, out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return Result{}, fmt.Errorf("heif-convert：%v %s", err, bytes.TrimSpace(msg))
	}
	conv, err := Stat(out)
	if err != nil {
		return Result{}, err
	}
	r, err := imagePreviewer{}.Preview(ctx, conv, lim)
	r.Format = "HEIC 照片"
	return r, err
}

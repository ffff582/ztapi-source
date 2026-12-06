package telegram

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/support"
	"golang.org/x/text/unicode/norm"
)

type grayOCRPrivacyKey struct{}

// A partial credential label is sufficient to veto a retry, even if its value
// could not be read. This supplements, never replaces, the worker's private-data policy.
var grayUncertainField = regexp.MustCompile(`(?i)api[ _-]?key|access[ _-]?key|密[钥碼码]|令牌|口令|token|password|passwd|authorization|bearer|credential|secret|余额|账单|帳單|billing|balance|invoice`)

type grayOCRWord struct {
	text string
	conf float64
	box  image.Rectangle
}

type grayOCRPage struct {
	text      string
	words     []grayOCRWord
	uncertain int
}

func parseGrayOCR(tsv string, bounds image.Rectangle) (grayOCRPage, error) {
	var page grayOCRPage
	if len(tsv) > 128<<10 {
		return page, errUnsafeImage
	}
	lines := strings.Split(strings.TrimSpace(tsv), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext" {
		return page, errUnsafeImage
	}
	var tokens []string
	for _, line := range lines[1:] {
		f := strings.SplitN(strings.TrimSuffix(line, "\r"), "\t", 12)
		if len(f) != 12 {
			return page, errUnsafeImage
		}
		switch f[0] {
		case "1", "2", "3", "4":
			if f[11] != "" {
				return page, errUnsafeImage
			}
			continue
		case "5":
		default:
			return page, errUnsafeImage
		}
		v, err := strconv.ParseFloat(f[10], 64)
		if err != nil || !(v >= 0 && v <= 100) || f[11] == "" || strings.IndexFunc(f[11], unicode.IsSpace) >= 0 {
			return page, errUnsafeImage
		}
		var coords [4]int
		for j := range coords {
			n, e := strconv.Atoi(f[6+j])
			if e != nil || n < 0 || n > 4096 {
				return page, errUnsafeImage
			}
			coords[j] = n
		}
		b := image.Rect(coords[0], coords[1], coords[0]+coords[2], coords[1]+coords[3])
		if b.Empty() || !b.In(bounds) {
			return page, errUnsafeImage
		}
		page.words = append(page.words, grayOCRWord{f[11], v, b})
		tokens = append(tokens, f[11])
		if v < 80 {
			page.uncertain++
		}
	}
	page.text = strings.Join(tokens, " ")
	if !trustOCRText(page.text) {
		return page, errUnsafeImage
	}
	return page, nil
}

func trustedTSV(tsv string) (string, error) {
	page, err := parseGrayOCR(tsv, image.Rect(0, 0, 4096, 4096))
	if err != nil || page.uncertain != 0 {
		return "", errUnsafeImage
	}
	return page.text, nil
}

func grayOCRResult(ctx context.Context, raw []byte, bounds image.Rectangle, tsv string, read func([]byte) (string, error)) (string, error) {
	first, err := parseGrayOCR(tsv, bounds)
	if err != nil || ctx.Err() != nil {
		return "", errUnsafeImage
	}
	if first.uncertain == 0 {
		return first.text, nil
	}
	unsafe, ok := ctx.Value(grayOCRPrivacyKey{}).(func(string) bool)
	if !ok || unsafe == nil || first.uncertain != 1 || len(first.words) > 128 {
		return "", errUnsafeImage
	}
	private := func(text string) bool {
		return unsafe(text) || grayUncertainField.MatchString(strings.Join(strings.Fields(norm.NFKC.String(text)), ""))
	}
	if private(first.text) {
		return "", errPrivateMedia
	}
	derived, err := grayDoubleForOCR(ctx, raw, bounds)
	if err != nil {
		return "", err
	}
	retry, err := read(derived)
	if err != nil || ctx.Err() != nil {
		return "", errUnsafeImage
	}
	second, err := parseGrayOCR(retry, image.Rect(0, 0, 2*bounds.Dx(), 2*bounds.Dy()))
	if err != nil {
		return "", errUnsafeImage
	}
	if private(second.text) {
		return "", errPrivateMedia
	}
	if second.uncertain != 0 || len(second.words) != len(first.words) {
		return "", errUnsafeImage
	}
	for i, old := range first.words {
		new := second.words[i]
		b := image.Rectangle{Min: old.box.Min.Mul(2), Max: old.box.Max.Mul(2)}
		overlap := new.box.Intersect(b)
		area := func(r image.Rectangle) int { return r.Dx() * r.Dy() }
		// Same words, in order, covering the same ink (at least 60% IoU).
		if overlap.Empty() || 5*area(overlap) < 3*(area(b)+area(new.box)-area(overlap)) {
			return "", errUnsafeImage
		}
		if old.text != new.text && (old.conf >= 80 || !oneInsertedRune(old.text, new.text)) {
			return "", errUnsafeImage
		}
	}
	return second.text, nil
}

// A reread may recover one missed glyph. Never delete or replace first-pass
// evidence, and never fill an expected word or status code from a dictionary.
func oneInsertedRune(old, new string) bool {
	a, b := []rune(old), []rune(new)
	if len(b) != len(a)+1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	return string(a[i:]) == string(b[i+1:])
}

type grayPNGWriter struct {
	ctx context.Context
	*cappedBuffer
}

func (w grayPNGWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.cappedBuffer.Write(p)
}

func grayDoubleForOCR(ctx context.Context, raw []byte, bounds image.Rectangle) ([]byte, error) {
	w, h := bounds.Dx(), bounds.Dy()
	if ctx.Err() != nil || len(raw) == 0 || len(raw) > support.MaxImageBytes || w < 1 || h < 1 || w > 2048 || h > 2048 || w*h > 1_000_000 {
		return nil, errUnsafeImage
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != w || cfg.Height != h {
		return nil, errUnsafeImage
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil || src.Bounds() != bounds {
		return nil, errUnsafeImage
	}
	dst := image.NewGray(image.Rect(0, 0, 2*w, 2*h))
	for y := 0; y < h; y++ {
		if ctx.Err() != nil {
			return nil, errUnsafeImage
		}
		line := dst.Pix[2*y*dst.Stride : (2*y+1)*dst.Stride]
		for x := 0; x < w; x++ {
			v := color.GrayModel.Convert(src.At(x, y)).(color.Gray).Y
			line[2*x], line[2*x+1] = v, v
		}
		copy(dst.Pix[(2*y+1)*dst.Stride:], line)
	}
	out := &cappedBuffer{limit: support.MaxImageBytes}
	if png.Encode(grayPNGWriter{ctx, out}, dst) != nil || ctx.Err() != nil {
		return nil, errUnsafeImage
	}
	return out.Bytes(), nil
}

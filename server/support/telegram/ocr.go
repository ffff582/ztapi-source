// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/support"
)

var errUnsafeImage = errors.New("local image inspection unavailable")
var errPrivateMedia = errors.New("private image rejected")
var privateImageRecord = regexp.MustCompile(`(?i)账单|帳單|余额|餘額|明细|交易(?:记录|流水|单号|金额)|(?:充值|支付|付款|消费|扣款|退款)(?:成功|记录|订单|金额|凭证)|订单号|银行(?:卡|账号)|收款|账(?:号|户)ID|用户(?:ID|编号)|支付宝|微信支付|二维码|billing|balance|invoice|receipt|statement|amount\s*(?:paid|due)|payment\s*(?:id|method|received)|transaction[ _-]?(?:id|history)|(?:account|user|order)[ _-]?(?:id|number)|qr[ _-]?code|(?:[$¥￥€£]|CNY|RMB|USD|USDT)\s*[0-9]|[0-9][0-9.,]*\s*(?:元|美元|人民币|USDT|USD|CNY)\b?`)
var opaqueImageSecret = regexp.MustCompile(`(?i)-----BEGIN|\b(?:gh[pousr]_|github_pat_|AKIA|AIza|xox[baprs]-|sk[-_]|rk[-_]|bind_)[a-z0-9_./+=-]{5,}|\beyJ[a-z0-9_-]{6,}\.|(?:bearer|basic)\s+[a-z0-9_./+=-]{6,}|[a-z0-9_-]{32,}|(?:password|secret|api[_ -]?key|token|密钥|令牌|密码)\s+[a-z0-9_./+=-]{8,}`)

func unsafeOCRRune(r rune) bool {
	return r == utf8.RuneError || unicode.In(r, unicode.Cf, unicode.Co) || unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r'
}

func trustOCRText(s string) bool {
	if len(s) > 12<<10 || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 3000 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "n/a", "unknown", "unreadable", "ocr failed", "no text", "no text detected", "无法识别", "未识别", "未识别到文字", "无文字", "识别失败":
		return false
	}
	meaningful, visible := 0, 0
	for _, r := range s {
		if unsafeOCRRune(r) {
			return false
		}
		if !unicode.IsSpace(r) {
			visible++
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
		}
	}
	return meaningful >= 2 && 3*meaningful >= visible
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *cappedBuffer) Len() int       { return b.buf.Len() }
func (b *cappedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *cappedBuffer) String() string { return b.buf.String() }
func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.overflow = true
		return 0, errUnsafeImage
	}
	return b.buf.Write(p)
}

// Decode bounded pixels and emit a fresh, lossless PNG. Never reuse a source
// palette, EXIF, auxiliary frames, profiles, trailers, or transparent RGB.
func canonicalGrayImage(ctx context.Context, in *support.ImageInput) (*support.ImageInput, error) {
	if in == nil || support.ValidateImage(in) != nil {
		return nil, errUnsafeImage
	}
	raw, err := base64.StdEncoding.DecodeString(in.DataBase64)
	if err != nil {
		return nil, errUnsafeImage
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 || int64(cfg.Width)*int64(cfg.Height) > 4_000_000 || ctx.Err() != nil {
		return nil, errUnsafeImage
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errUnsafeImage
	}
	b := src.Bounds()
	if b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return nil, errUnsafeImage
	}
	// Keep 16-bit precision only where it exists in the source.
	var dst image.Image
	var set func(int, int, color.Color)
	switch src.(type) {
	case *image.RGBA64, *image.NRGBA64, *image.Gray16:
		p := image.NewRGBA64(image.Rect(0, 0, b.Dx(), b.Dy()))
		dst, set = p, p.Set
	default:
		p := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		dst, set = p, p.Set
	}
	mask := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	lo, hi := uint8(255), uint8(0)
	for y := 0; y < b.Dy(); y++ {
		if ctx.Err() != nil {
			return nil, errUnsafeImage
		}
		for x := 0; x < b.Dx(); x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			_, _, _, a := c.RGBA()
			if a != 0xffff {
				return nil, errUnsafeImage
			}
			set(x, y, c)
			v := color.GrayModel.Convert(c).(color.Gray).Y
			mask.Pix[y*mask.Stride+x] = v
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	if hasQRLocator(mask, uint8((int(lo)+int(hi))/2)) || ctx.Err() != nil {
		return nil, errUnsafeImage
	}
	out := &cappedBuffer{limit: support.MaxImageBytes}
	if err := png.Encode(out, dst); err != nil || ctx.Err() != nil {
		return nil, errUnsafeImage
	}
	return &support.ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(out.Bytes())}, nil
}

// Conservative locator check also catches damaged codes that a decoder cannot
// read. The production OCR adapter additionally runs an independent QR decoder.
func hasQRLocator(m *image.Gray, threshold uint8) bool {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	match := func(a [5]int) bool {
		// A missing quiet zone can merge an outer ring into the background.
		// Its presence still matters, but its apparent thickness need not match.
		module := (a[2] + 1) / 3
		a[0], a[4] = min(a[0], module), min(a[4], module)
		sum := a[0] + a[1] + a[2] + a[3] + a[4]
		if sum < 7 {
			return false
		}
		for i, v := range a {
			k := 1
			if i == 2 {
				k = 3
			}
			if v == 0 || 14*v < k*sum || 14*v > 3*k*sum {
				return false
			}
		}
		return true
	}
	for y := 0; y < h; y++ {
		var runs [5]int
		last := m.Pix[y*m.Stride] <= threshold
		for x := 0; x <= w; x++ {
			v := !last
			if x < w {
				v = m.Pix[y*m.Stride+x] <= threshold
			}
			if v != last {
				if match(runs) {
					cx := x - runs[4] - runs[3] - (runs[2]+1)/2
					var a [5]int
					up := 0
					maxRun := 2*runs[2] + 2
					for _, dy := range []int{-1, 1} {
						py := y
						if dy > 0 {
							py++
						}
						for j := 0; j < 3; j++ {
							i := 2 + j*dy
							for py >= 0 && py < h && (m.Pix[py*m.Stride+cx] <= threshold) == (last == (j%2 == 0)) && a[i] <= maxRun {
								a[i]++
								py += dy
							}
							if dy < 0 && j == 0 {
								up = a[i]
							}
						}
					}
					if match(a) && a[2] <= maxRun && 2*a[2] >= runs[2] {
						cy := y - up + 1 + (a[2]-1)/2
						mx, my := (runs[2]+1)/3, (a[2]+1)/3
						if qrFinderGrid(m, threshold, cx, cy, mx, my, last) {
							return true
						}
					}
				}
				copy(runs[:], runs[1:])
				runs[4] = 0
				last = v
			}
			runs[4]++
		}
	}
	return false
}

// Antialiased text can match both run ratios and the four corners. Verify
// the full seven-by-seven finder, not just intersections of font strokes.
func qrFinderGrid(m *image.Gray, threshold uint8, cx, cy, mx, my int, dark bool) bool {
	if mx < 1 || my < 1 || cx-3*mx < 0 || cy-3*my < 0 || cx+3*mx >= m.Rect.Dx() || cy+3*my >= m.Rect.Dy() {
		return false
	}
	for y := -3; y <= 3; y++ {
		for x := -3; x <= 3; x++ {
			ring := max(x, -x, y, -y)
			value := m.Pix[(cy+y*my)*m.Stride+cx+x*mx] <= threshold
			if (value == dark) != (ring != 2) {
				return false
			}
		}
	}
	return true
}

var ocrSlot = make(chan struct{}, 1)

// ImageMagick spools a nonseekable PNG to disk. Supply seekable stdin from an
// unnamed tmpfs inode instead; verify the opened inode's mount before writing
// any pixels. A host without this facility must reject the image.
func grayQRStdin(raw []byte) (*os.File, error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || len(raw) == 0 || len(raw) > support.MaxImageBytes {
		return nil, errUnsafeImage
	}
	const linuxAMD64OTmpfile = 0x410000 // __O_TMPFILE | O_DIRECTORY
	f, err := os.OpenFile("/dev/shm", linuxAMD64OTmpfile|os.O_RDWR, 0400)
	if err != nil {
		return nil, errUnsafeImage
	}
	defer f.Close()
	fd := strconv.FormatUint(uint64(f.Fd()), 10)
	info, err := os.ReadFile("/proc/self/fdinfo/" + fd)
	if err != nil {
		return nil, errUnsafeImage
	}
	var id string
	for _, line := range strings.Split(string(info), "\n") {
		if value, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			id = strings.TrimSpace(value)
		}
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || id == "" {
		return nil, errUnsafeImage
	}
	for _, line := range strings.Split(string(mounts), "\n") {
		pre, post, ok := strings.Cut(line, " - ")
		if !ok || !strings.HasPrefix(pre, id+" ") || !strings.HasPrefix(post, "tmpfs ") {
			continue
		}
		if n, err := f.Write(raw); err != nil || n != len(raw) {
			return nil, errUnsafeImage
		}
		// Reopen with a fresh offset and no write access before handing fd 0 to zbar.
		ro, err := os.Open("/proc/self/fd/" + fd)
		if err != nil {
			return nil, errUnsafeImage
		}
		return ro, nil
	}
	return nil, errUnsafeImage
}

// LocalTesseractOCR is the Linux sidecar adapter. Both programs receive only a canonical
// PNG on stdin. No shell, inherited environment, customer files, text logs or
// external OCR service. prlimit and container isolation are both required.
func LocalTesseractOCR(ctx context.Context, in *support.ImageInput) (string, error) {
	select {
	case ocrSlot <- struct{}{}:
		defer func() { <-ocrSlot }()
	default:
		return "", errUnsafeImage
	}
	if ctx.Err() != nil || in == nil || in.MIMEType != "image/png" || support.ValidateImage(in) != nil {
		return "", errUnsafeImage
	}
	raw, err := base64.StdEncoding.DecodeString(in.DataBase64)
	if err != nil {
		return "", errUnsafeImage
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "png" || c.Width > 4096 || c.Height > 4096 || int64(c.Width)*int64(c.Height) > 4_000_000 {
		return "", errUnsafeImage
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	run := func(stdin io.Reader, output io.Writer, program string, args ...string) error {
		limits := []string{"--as=536870912", "--cpu=8", "--fsize=0", "--core=0", "--nofile=48", "--", program}
		cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", append(limits, args...)...)
		cmd.Env = []string{"LANG=C", "LC_ALL=C", "HOME=/nonexistent", "TMPDIR=/nonexistent", "OMP_THREAD_LIMIT=1", "MAGICK_THREAD_LIMIT=1"}
		cmd.Dir = "/"
		cmd.WaitDelay = time.Second
		warnings := &cappedBuffer{limit: 4096}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, output, warnings
		err := cmd.Run()
		if warnings.Len() != 0 || warnings.overflow || ctx.Err() != nil {
			return errUnsafeImage
		}
		return err
	}
	var status *exec.ExitError
	stdin, err := grayQRStdin(raw)
	if err != nil {
		return "", errUnsafeImage
	}
	err = run(stdin, io.Discard, "/usr/bin/zbarimg", "--quiet", "--nodbus", "--set", "disable", "--set", "qrcode.enable", "png:/proc/self/fd/0")
	stdin.Close()
	if !errors.As(err, &status) || status.ExitCode() != 4 {
		return "", errUnsafeImage
	}
	out := &cappedBuffer{limit: 128 << 10}
	if run(bytes.NewReader(raw), out, "/usr/bin/tesseract", "stdin", "stdout", "-l", "chi_sim+eng", "--dpi", "300", "--psm", "11", "tsv") != nil {
		return "", errUnsafeImage
	}
	return trustedTSV(out.String())
}

func trustedTSV(tsv string) (string, error) {
	lines := strings.Split(strings.TrimSpace(tsv), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext" {
		return "", errUnsafeImage
	}
	var words []string
	for _, line := range lines[1:] {
		f := strings.SplitN(strings.TrimSuffix(line, "\r"), "\t", 12)
		if len(f) != 12 {
			return "", errUnsafeImage
		}
		if f[0] != "5" {
			if f[0] != "1" && f[0] != "2" && f[0] != "3" && f[0] != "4" {
				return "", errUnsafeImage
			}
			continue
		}
		conf, e := strconv.ParseFloat(f[10], 64)
		if e != nil || !(conf >= 80 && conf <= 100) || strings.TrimSpace(f[11]) == "" {
			return "", errUnsafeImage
		}
		words = append(words, f[11])
	}
	s := strings.Join(words, " ")
	if !trustOCRText(s) {
		return "", errUnsafeImage
	}
	return s, nil
}

package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
)

const rereadHeader = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n"

func rereadSample(scale int, word, confidence string) string {
	return rereadHeader + fmt.Sprintf("5\t1\t1\t1\t1\t1\t0\t0\t%d\t%d\t96\tHTTP\n5\t1\t1\t1\t1\t2\t%d\t0\t%d\t%d\t%s\t%s\n",
		30*scale, 10*scale, 36*scale, 16*scale, 10*scale, confidence, word)
}

func TestGrayRereadRequiresBothPassesAndPrivacy(t *testing.T) {
	im := image.NewGray(image.Rect(0, 0, 64, 24))
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	one, two := rereadSample(1, "53", "44"), rereadSample(2, "503", "83")
	for _, tc := range []struct {
		name, first, second, denied string
		calls                       int
		want                        string
	}{
		{"correction", one, two, "", 1, "HTTP 503"},
		{"already-confident", rereadSample(1, "503", "80"), "", "", 0, "HTTP 503"},
		{"private-first", one, two, "HTTP 53", 0, ""},
		{"suspect-label", strings.Replace(one, "HTTP", "API_key", 1), two, "", 0, ""},
		{"private-second", one, two, "HTTP 503", 1, ""},
		{"still-low", one, rereadSample(2, "503", "79.99"), "", 1, ""},
		{"lost-word", one, strings.Replace(two, "HTTP", "FTP", 1), "", 1, ""},
		{"changed-uncertain-evidence", one, rereadSample(2, "50X", "90"), "", 1, ""},
		{"box-drift", one, strings.Replace(two, "\t72\t0\t", "\t10\t0\t", 1), "", 1, ""},
		{"second-drops-token", one, strings.Split(two, "\n")[0] + "\n" + strings.Split(two, "\n")[1], "", 1, ""},
		{"malformed", rereadSample(1, "53", "NaN"), two, "", 0, ""},
		{"second-low-word", strings.Replace(one, "\t96\t", "\t48\t", 1), two, "", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			ctx := context.WithValue(context.Background(), grayOCRPrivacyKey{}, func(s string) bool { return tc.denied != "" && strings.Contains(s, tc.denied) })
			got, err := grayOCRResult(ctx, b.Bytes(), im.Bounds(), tc.first, func(raw []byte) (string, error) {
				calls++
				conf, err := png.DecodeConfig(bytes.NewReader(raw))
				if err != nil || conf.Width != 128 || conf.Height != 48 {
					t.Fatal("not a bounded full-frame 2x PNG")
				}
				return tc.second, nil
			})
			if got != tc.want || (err == nil) != (tc.want != "") || calls != tc.calls {
				t.Fatalf("accepted=%v calls=%d", err == nil, calls)
			}
			if tc.denied != "" && !errors.Is(err, errPrivateMedia) {
				t.Fatal("private read not vetoed")
			}
		})
	}
}

func TestGrayRereadBoundedAndFailsClosed(t *testing.T) {
	base := context.WithValue(context.Background(), grayOCRPrivacyKey{}, func(string) bool { return false })
	cancelled, cancel := context.WithCancel(base)
	cancel()
	for _, tc := range []struct {
		ctx    context.Context
		bounds image.Rectangle
	}{
		{context.Background(), image.Rect(0, 0, 64, 24)}, {cancelled, image.Rect(0, 0, 64, 24)},
		{base, image.Rect(0, 0, 2049, 24)}, {base, image.Rect(0, 0, 1001, 1000)},
		{base, image.Rect(0, 0, 64, 24)},
	} {
		got, err := grayOCRResult(tc.ctx, nil, tc.bounds, rereadSample(1, "53", "44"), func([]byte) (string, error) { t.Fatal("forbidden reread"); return "", nil })
		if got != "" || err == nil {
			t.Fatal("invalid reread admitted")
		}
	}
}

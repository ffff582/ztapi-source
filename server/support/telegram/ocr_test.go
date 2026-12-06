// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/support"
	"github.com/boombuler/barcode/qr"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

func TestGrayQRIsRejectedEvenWithConfidentOCR(t *testing.T) {
	code, err := qr.Encode("synthetic-public-fixture", qr.M, qr.Auto)
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range []bool{false, true} {
		pic := image.NewGray(image.Rect(0, 0, 160, 140))
		for i := range pic.Pix {
			pic.Pix[i] = 255
		}
		for y := 0; y < code.Bounds().Dy()*3; y++ {
			for x := 0; x < code.Bounds().Dx()*3; x++ {
				v := color.GrayModel.Convert(code.At(x/3, y/3)).(color.Gray)
				if inv {
					v.Y = 255 - v.Y
				}
				pic.SetGray(x+23, y+11, v)
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, pic); err != nil {
			t.Fatal(err)
		}
		if _, err := canonicalGrayImage(context.Background(), &support.ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(b.Bytes())}); err == nil {
			t.Fatal("QR passed the pre-OCR pixel gate")
		}
	}
}

func TestGrayOCRConfidenceAndBounds(t *testing.T) {
	for _, s := range []string{"unreadable", " OCR failed ", "无法识别", "N/A", "????????OK??????????"} {
		if trustOCRText(s) {
			t.Fatal("unreliable OCR placeholder accepted")
		}
	}
	header := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n"
	word := "5\t1\t1\t1\t1\t1\t0\t0\t40\t12\t"
	for _, invalid := range []string{"", header, header + word + "25.3\terror", header + word + "NaN\terror", header + word + "100\t???", header + word + "99\terror\n" + word + "1\tsecret", header + word + "99\ta\u202eb"} {
		if _, err := trustedTSV(invalid); err == nil {
			t.Fatal("untrustworthy OCR accepted")
		}
	}
	if got, err := trustedTSV(header + word + "92.4\t错误\n" + word + "98\tHTTP"); err != nil || got != "错误 HTTP" {
		t.Fatal("confident bilingual OCR rejected")
	}
	out := &cappedBuffer{limit: 10}
	_, err := io.Copy(out, io.LimitReader(strings.NewReader(strings.Repeat("x", 50)), 50))
	if err == nil || out.Len() > 10 {
		t.Fatal("subprocess output limit bypassed")
	}
}

func TestGrayImageLimitsBeforeDecode(t *testing.T) {
	i := image.NewGray(image.Rect(0, 0, 4100, 2))
	var b bytes.Buffer
	if err := png.Encode(&b, i); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalGrayImage(context.Background(), &support.ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(b.Bytes())}); err == nil {
		t.Fatal("oversized image accepted")
	}
}

func TestGrayOrdinaryErrorScreenshotKeepsPixels(t *testing.T) {
	im := image.NewGray(image.Rect(0, 0, 360, 80))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: im, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(10, 30)}
	d.DrawString("Configuration: HTTP 403 Forbidden")
	d.Dot = fixed.P(10, 50)
	d.DrawString("Base URL: https://example.invalid/v1")
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalGrayImage(context.Background(), &support.ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(b.Bytes())}); err != nil {
		t.Fatal("clean technical screenshot failed structural inspection")
	}
}

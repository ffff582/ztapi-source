package service

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/vp8"
	"golang.org/x/image/vp8l"
	"golang.org/x/image/webp"
)

func validWorkbenchRaster(mime string, data []byte) bool {
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch mime {
	case "image/png":
		if !workbenchStaticPNG(data) {
			return false
		}
		config, decode = png.DecodeConfig, png.Decode
	case "image/jpeg":
		if !workbenchSingleJPEG(data) {
			return false
		}
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	case "image/webp":
		if !workbenchStaticWebP(data) {
			return false
		}
		config, decode = webp.DecodeConfig, webp.Decode
	default:
		return false
	}
	cfg, err := config(bytes.NewReader(data))
	if err != nil || !workbenchRasterSize(cfg.Width, cfg.Height) {
		return false
	}
	img, err := decode(bytes.NewReader(data))
	return err == nil && img.Bounds().Dx() == cfg.Width && img.Bounds().Dy() == cfg.Height
}

func workbenchRasterSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 4096 && h <= 4096 && w*h <= 4*1024*1024
}

// The standard decoder verifies CRCs and pixels but ignores animation and
// unknown critical chunks and does not require EOF after IEND.
func workbenchStaticPNG(data []byte) bool {
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return false
	}
	for data = data[8:]; len(data) >= 12; {
		n := binary.BigEndian.Uint32(data)
		if n > uint32(len(data)-12) {
			return false
		}
		switch string(data[4:8]) {
		case "acTL", "fcTL", "fdAT":
			return false
		case "IEND":
			return n == 0 && len(data) == 12
		case "IHDR", "PLTE", "IDAT":
		default:
			if data[4]&0x20 == 0 {
				return false
			}
		}
		data = data[12+int(n):]
	}
	return false
}

// The JPEG decoder buffers past EOI. Find the first real EOI marker without
// treating stuffed bytes or marker-like bytes in metadata as delimiters.
func workbenchSingleJPEG(data []byte) bool {
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return false
	}
	scan := false
	for data = data[2:]; len(data) > 0; {
		start := bytes.IndexByte(data, 0xff)
		if start < 0 || !scan && start != 0 {
			return false
		}
		data = data[start+1:]
		for len(data) > 0 && data[0] == 0xff {
			data = data[1:]
		}
		if len(data) == 0 {
			return false
		}
		marker := data[0]
		data = data[1:]
		switch {
		case marker == 0xd9:
			return len(data) == 0
		case marker == 0 || 0xd0 <= marker && marker <= 0xd7:
			if !scan {
				return false
			}
			continue
		case marker == 0xd8 || len(data) < 2:
			return false
		}
		n := int(binary.BigEndian.Uint16(data))
		if n < 2 || n > len(data) {
			return false
		}
		scan = marker == 0xda
		data = data[n:]
	}
	return false
}

// WebP DecodeConfig may report only the VP8X canvas. Check the image bitstream
// dimensions independently before full decode can allocate the pixel buffer.
func workbenchStaticWebP(data []byte) bool {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" ||
		binary.LittleEndian.Uint32(data[4:8]) != uint32(len(data)-8) {
		return false
	}
	var canvasW, canvasH int
	var flags byte
	var pixels, alpha bool
	seen := make(map[string]bool)
	for data = data[12:]; len(data) > 0; {
		if len(data) < 8 {
			return false
		}
		kind := string(data[:4])
		n := binary.LittleEndian.Uint32(data[4:8])
		padded := uint64(n) + uint64(n%2)
		if padded > uint64(len(data)-8) || n%2 != 0 && data[8+int(n)] != 0 || seen[kind] {
			return false
		}
		seen[kind] = true
		chunk := data[8 : 8+int(n)]
		switch kind {
		case "VP8X":
			if len(seen) != 1 || n != 10 || chunk[0]&0xc3 != 0 || chunk[1]|chunk[2]|chunk[3] != 0 {
				return false
			}
			flags = chunk[0]
			canvasW = 1 + int(chunk[4]) + int(chunk[5])<<8 + int(chunk[6])<<16
			canvasH = 1 + int(chunk[7]) + int(chunk[8])<<8 + int(chunk[9])<<16
			if !workbenchRasterSize(canvasW, canvasH) {
				return false
			}
		case "ALPH":
			if flags&0x10 == 0 || pixels || len(chunk) < 2 || chunk[0]&0xc0 != 0 {
				return false
			}
			alpha = true
		case "ICCP":
			if flags&0x20 == 0 || pixels || alpha {
				return false
			}
		case "EXIF", "XMP ":
			if !pixels || kind == "EXIF" && flags&0x08 == 0 || kind == "XMP " && flags&0x04 == 0 {
				return false
			}
		case "VP8 ", "VP8L":
			if pixels || kind == "VP8L" && alpha || kind == "VP8 " && ((flags&0x10 != 0) != alpha) {
				return false
			}
			w, h := workbenchWebPFrameSize(kind, chunk)
			if !workbenchRasterSize(w, h) || canvasW != 0 && (w != canvasW || h != canvasH) {
				return false
			}
			pixels = true
		default: // Includes ANIM, ANMF and unsupported extensions.
			return false
		}
		data = data[8+int(padded):]
	}
	return pixels && (flags&0x20 != 0) == seen["ICCP"] && (flags&0x08 != 0) == seen["EXIF"] && (flags&0x04 != 0) == seen["XMP "]
}

func workbenchWebPFrameSize(kind string, chunk []byte) (int, int) {
	r := bytes.NewReader(chunk)
	if kind == "VP8L" {
		cfg, err := vp8l.DecodeConfig(r)
		if err != nil {
			return 0, 0
		}
		return cfg.Width, cfg.Height
	}
	d := vp8.NewDecoder()
	d.Init(r, len(chunk))
	cfg, err := d.DecodeFrameHeader()
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

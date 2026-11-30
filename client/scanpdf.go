//go:build !assembly || m_property

package main

// Page photos to one PDF, for a signed lease the administrator scanned with
// a phone. Standard library only: each photo is decoded, turned upright by
// its EXIF orientation, scaled to at most scanMaxSide pixels, re-encoded as
// a JPEG (which drops every EXIF field, the phone's location among them)
// and placed on its own US Letter page. No cropping or straightening: that
// would need a new library (Nicky's scope, 2026-11-20).

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // PNG pages decode too
	"net/http"
	"strconv"
)

const (
	scanMaxPages   = 60
	scanMaxSide    = 2200 // pixels: about 200 dots per inch on a letter page
	scanQuality    = 82
	scanPageWidth  = 612 // points: US Letter
	scanPageHeight = 792
	scanMargin     = 18
)

var (
	errScanNoPages  = errors.New("scan: no pages")
	errScanTooMany  = errors.New("scan: too many pages")
	errScanFormat   = errors.New("scan: not a JPEG or PNG photo")
	errScanTooLarge = errors.New("scan: photo too large")
)

// scanMaxPixels bounds one photo before it is decoded: 50 megapixels.
const scanMaxPixels = 50_000_000

// pagesToPDF makes one PDF of the photos, one page each, in order.
func pagesToPDF(photos [][]byte) ([]byte, error) {
	if len(photos) == 0 {
		return nil, errScanNoPages
	}
	if len(photos) > scanMaxPages {
		return nil, errScanTooMany
	}
	pages := make([]scanPage, 0, len(photos))
	for _, p := range photos {
		pg, err := scanPrepare(p)
		if err != nil {
			return nil, err
		}
		pages = append(pages, pg)
	}
	return writeScanPDF(pages), nil
}

type scanPage struct {
	jpeg []byte
	w, h int
}

// scanPrepare decodes one photo and returns it upright, scaled and
// re-encoded.
func scanPrepare(b []byte) (scanPage, error) {
	ct := http.DetectContentType(b)
	if ct != "image/jpeg" && ct != "image/png" {
		return scanPage{}, errScanFormat
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return scanPage{}, errScanFormat
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > scanMaxPixels {
		return scanPage{}, errScanTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return scanPage{}, errScanFormat
	}
	src := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	draw.Draw(src, src.Bounds(), img, img.Bounds().Min, draw.Src)
	orientation := 1
	if ct == "image/jpeg" {
		orientation = exifOrientation(b)
	}
	out := orient(shrink(src, scanMaxSide), orientation)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: scanQuality}); err != nil {
		return scanPage{}, errScanFormat
	}
	return scanPage{jpeg: buf.Bytes(), w: out.Bounds().Dx(), h: out.Bounds().Dy()}, nil
}

// shrink scales img down so its longer side is at most max pixels,
// averaging each block of source pixels. A smaller image is kept as it is.
func shrink(img *image.RGBA, max int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	long := w
	if h > long {
		long = h
	}
	if long <= max {
		return img
	}
	dw, dh := w*max/long, h*max/long
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0, y1 := y*h/dh, (y+1)*h/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0, x1 := x*w/dw, (x+1)*w/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, b, n uint64
			for sy := y0; sy < y1; sy++ {
				row := img.Pix[sy*img.Stride+x0*4 : sy*img.Stride+x1*4]
				for i := 0; i < len(row); i += 4 {
					r, g, b = r+uint64(row[i]), g+uint64(row[i+1]), b+uint64(row[i+2])
					n++
				}
			}
			o := y*dst.Stride + x*4
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(b/n), 0xff
		}
	}
	return dst
}

// orient turns img upright for an EXIF orientation, 1 to 8.
func orient(img *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(dst.Pix[y*dst.Stride+x*4:y*dst.Stride+x*4+4], img.Pix[sy*img.Stride+sx*4:sy*img.Stride+sx*4+4])
		}
	}
	return dst
}

// exifOrientation reads the orientation tag (0x0112) of a JPEG's EXIF
// block; 1 (upright) when there is none or it cannot be read.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xDA || marker == 0xD9 { // image data or end: no EXIF before it
			return 1
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return 1
		}
		seg := b[i+4 : i+2+n]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	count := int(bo.Uint16(t[off:]))
	for k := 0; k < count; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 { // SHORT
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// writeScanPDF lays out one image per US Letter page, fitted inside the
// margin and centered. Objects: 1 catalog, 2 page tree, then for page k
// the page, its content and its image.
func writeScanPDF(pages []scanPage) []byte {
	var buf bytes.Buffer
	var offsets []int
	obj := func(body func()) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n", len(offsets))
		body()
		buf.WriteString("\nendobj\n")
	}
	buf.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	obj(func() { buf.WriteString("<< /Type /Catalog /Pages 2 0 R >>") })
	obj(func() {
		buf.WriteString("<< /Type /Pages /Kids [")
		for k := range pages {
			fmt.Fprintf(&buf, " %d 0 R", 3+3*k)
		}
		fmt.Fprintf(&buf, " ] /Count %d >>", len(pages))
	})
	for k, p := range pages {
		content, img := 4+3*k, 5+3*k
		availW, availH := float64(scanPageWidth-2*scanMargin), float64(scanPageHeight-2*scanMargin)
		scale := availW / float64(p.w)
		if s := availH / float64(p.h); s < scale {
			scale = s
		}
		dw, dh := float64(p.w)*scale, float64(p.h)*scale
		x, y := (scanPageWidth-dw)/2, (scanPageHeight-dh)/2
		stream := "q " + num(dw) + " 0 0 " + num(dh) + " " + num(x) + " " + num(y) + " cm /Im0 Do Q"
		obj(func() {
			fmt.Fprintf(&buf, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
				scanPageWidth, scanPageHeight, img, content)
		})
		obj(func() {
			fmt.Fprintf(&buf, "<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream)
		})
		obj(func() {
			fmt.Fprintf(&buf, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n",
				p.w, p.h, len(p.jpeg))
			buf.Write(p.jpeg)
			buf.WriteString("\nendstream")
		})
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}

// num writes a PDF number with two decimals.
func num(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) }

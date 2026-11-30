//go:build !assembly || m_property

package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"regexp"
	"strconv"
	"testing"
)

// halves is a synthetic photo: left half red, right half blue.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 220, A: 255}
			if x >= w/2 {
				c = color.RGBA{B: 220, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation puts an EXIF block with only the orientation tag right
// after the JPEG's start, as a phone does.
func withOrientation(j []byte, o uint16) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM\x00\x2a")
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))
	_ = binary.Write(&tiff, binary.BigEndian, []uint16{0x0112, 3})
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(&tiff, binary.BigEndian, []uint16{o, 0})
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0))
	seg := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(out[4:], uint16(len(seg)+2))
	out = append(out, seg...)
	return append(out, j[2:]...)
}

var imgRE = regexp.MustCompile(`/Width (\d+) /Height (\d+) [^>]*/DCTDecode /Length (\d+) >>\nstream\n`)

// pdfImages checks the PDF's structure and returns its page images.
func pdfImages(t *testing.T, pdf []byte) []image.Image {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(pdf, []byte("%%EOF\n")) {
		t.Fatal("not a PDF")
	}
	// Every xref offset points at its object.
	x := bytes.LastIndex(pdf, []byte("startxref\n"))
	at, _ := strconv.Atoi(string(bytes.TrimSpace(pdf[x+10 : bytes.LastIndex(pdf, []byte("%%EOF"))])))
	lines := bytes.Split(pdf[at:], []byte("\n"))
	n, _ := strconv.Atoi(string(bytes.Fields(lines[1])[1]))
	for k := 1; k < n; k++ {
		off, _ := strconv.Atoi(string(lines[2+k][:10]))
		if !bytes.HasPrefix(pdf[off:], []byte(strconv.Itoa(k)+" 0 obj\n")) {
			t.Fatalf("xref entry %d is wrong", k)
		}
	}
	var out []image.Image
	for _, m := range imgRE.FindAllSubmatchIndex(pdf, -1) {
		length, _ := strconv.Atoi(string(pdf[m[6]:m[7]]))
		img, err := jpeg.Decode(bytes.NewReader(pdf[m[1] : m[1]+length]))
		if err != nil {
			t.Fatalf("page image: %v", err)
		}
		w, _ := strconv.Atoi(string(pdf[m[2]:m[3]]))
		if img.Bounds().Dx() != w {
			t.Errorf("declared width %d, image %d", w, img.Bounds().Dx())
		}
		out = append(out, img)
	}
	return out
}

func reddish(c color.Color) bool { r, _, b, _ := c.RGBA(); return r > 3*b }
func bluish(c color.Color) bool  { r, _, b, _ := c.RGBA(); return b > 3*r }

func TestPagesToPDF(t *testing.T) {
	var pngPage bytes.Buffer
	if err := png.Encode(&pngPage, halves(3000, 1000)); err != nil {
		t.Fatal(err)
	}
	upright := jpegOf(t, halves(40, 20))
	sideways := withOrientation(upright, 6) // the phone was turned: rotate 90 degrees clockwise
	if exifOrientation(sideways) != 6 || exifOrientation(upright) != 1 {
		t.Fatal("orientation not read")
	}
	pdf, err := pagesToPDF([][]byte{upright, sideways, pngPage.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, []byte("/Count 3 >>")) {
		t.Error("not three pages")
	}
	imgs := pdfImages(t, pdf)
	if len(imgs) != 3 {
		t.Fatalf("%d images", len(imgs))
	}
	if b := imgs[0].Bounds(); b.Dx() != 40 || b.Dy() != 20 || !reddish(imgs[0].At(5, 10)) || !bluish(imgs[0].At(35, 10)) {
		t.Errorf("page 1 %v", b)
	}
	// Turned upright: the left (red) half is now on top.
	if b := imgs[1].Bounds(); b.Dx() != 20 || b.Dy() != 40 || !reddish(imgs[1].At(10, 5)) || !bluish(imgs[1].At(10, 35)) {
		t.Errorf("page 2 %v", b)
	}
	// Scaled to scanMaxSide on its long side.
	if b := imgs[2].Bounds(); b.Dx() != scanMaxSide || b.Dy() != 733 || !reddish(imgs[2].At(100, 300)) || !bluish(imgs[2].At(2100, 300)) {
		t.Errorf("page 3 %v", b)
	}
	// The phone's EXIF block (where its location would be) is not kept.
	if bytes.Contains(pdf, []byte("Exif\x00\x00")) {
		t.Error("EXIF kept in the PDF")
	}

	for name, in := range map[string][][]byte{
		"none":     nil,
		"not jpeg": {[]byte("SYNTH not a photo")},
		"heic":     {append([]byte{0, 0, 0, 0x18}, []byte("ftypheic")...)},
	} {
		if _, err := pagesToPDF(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := make([][]byte, scanMaxPages+1)
	for i := range many {
		many[i] = upright
	}
	if _, err := pagesToPDF(many); err != errScanTooMany {
		t.Errorf("too many: %v", err)
	}
}

// Every EXIF orientation maps the red-left photo the right way round.
func TestOrient(t *testing.T) {
	src := halves(4, 2) // red at x 0-1, blue at x 2-3
	for o, redAt := range map[int]image.Point{1: {0, 0}, 2: {3, 0}, 3: {3, 1}, 4: {0, 1}, 5: {0, 0}, 6: {0, 0}, 7: {0, 3}, 8: {0, 3}} {
		got := orient(src, o)
		if o >= 5 && got.Bounds().Dx() != 2 {
			t.Errorf("%d: not turned", o)
		}
		if !reddish(got.At(redAt.X, redAt.Y)) {
			t.Errorf("orientation %d: %v not red", o, redAt)
		}
	}
}

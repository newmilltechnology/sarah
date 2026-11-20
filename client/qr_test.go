package main

import (
	"strings"
	"testing"

	"rsc.io/qr"
)

func TestDrawQR(t *testing.T) {
	uri := "otpauth://totp/SYNTH%20Clinic:synth.staff@example.invalid?secret=SYNTHSECRETVALUE&issuer=SYNTH%20Clinic"
	svg := string(drawQR(uri))
	if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") {
		t.Fatalf("not an svg: %.40q", svg)
	}
	if strings.Contains(svg, "SYNTH") || strings.Contains(svg, "otpauth") {
		t.Fatal("the text itself appears in the markup")
	}
	c, err := qr.Encode(uri, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	black := 0
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				black++
			}
		}
	}
	if got := strings.Count(svg, "h1v1h-1z"); got != black || black == 0 {
		t.Errorf("drew %d squares, want %d", got, black)
	}
	if qrSVG == nil {
		t.Error("the enrollment page has no QR drawer")
	}
}

func TestDrawQRTooLong(t *testing.T) {
	if got := drawQR(strings.Repeat("SYNTH", 2000)); got != "" {
		t.Error("an oversized text should draw nothing")
	}
}

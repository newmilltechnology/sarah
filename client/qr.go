package main

import (
	"fmt"
	"html/template"
	"strings"

	"rsc.io/qr"
)

// qrQuiet is the blank border, in modules, the QR standard asks for.
const qrQuiet = 4

func init() { qrSVG = drawQR }

// drawQR draws text as a QR code in an inline SVG (Nicky approved rsc.io/qr,
// 2026-11-20). The SVG is built here from the code's grid alone, so nothing
// of text reaches the markup except as black and white squares; it needs no
// image source, script or style beyond the window's own. An empty result
// means the text did not fit, and the page shows the typed key alone.
func drawQR(text string) template.HTML {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	n := c.Size + 2*qrQuiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" shape-rendering="crispEdges" role="img" aria-label="QR code for your authenticator app">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+qrQuiet, y+qrQuiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return template.HTML(b.String()) // built only from numbers above
}

package devices

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

// QR is the QR code of a pairing link (DECISIONS 227): size modules a side,
// row by row, one bit each, the first module in the high bit of the first
// byte. The page draws it and the terminal draws the same code. Error
// correction M: a phone reads it off a screen at an angle.
func QR(text string) (size int, modules []byte, err error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return 0, nil, fmt.Errorf("make the QR code: %w", err)
	}
	modules = make([]byte, (c.Size*c.Size+7)/8)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				i := y*c.Size + x
				modules[i/8] |= 1 << (7 - i%8)
			}
		}
	}
	return c.Size, modules, nil
}

// QRText draws a QR code for a terminal: two rows per line in half blocks,
// dark modules as spaces on a light quiet zone, so it scans on a dark or a
// light terminal alike.
func QRText(size int, modules []byte) string {
	const quiet = 2
	dark := func(x, y int) bool {
		if x < 0 || y < 0 || x >= size || y >= size {
			return false
		}
		i := y*size + x
		return modules[i/8]&(1<<(7-i%8)) != 0
	}
	var b strings.Builder
	for y := -quiet; y < size+quiet; y += 2 {
		for x := -quiet; x < size+quiet; x++ {
			top, bottom := !dark(x, y), !dark(x, y+1) // light modules are drawn
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

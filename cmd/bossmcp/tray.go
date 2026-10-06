package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"

	assets "github.com/trumae/goboss/web"
)

// trayIcons reuses BOSS's own favicon (scripts/gen-favicon.go: a white
// "B" on black, 16/32/48px) instead of drawing a second brand mark. The
// .ico is already embedded in the root module's assets package, so this
// adds no file and no build step.
func trayIcons() ([]image.Image, error) {
	ico, err := assets.StaticFS.ReadFile("static/favicon.ico")
	if err != nil {
		return nil, err
	}
	return decodeICO(ico)
}

// decodeICO handles only what gen-favicon.go writes: an ICONDIR whose
// entries are all embedded PNGs. A legacy BMP-in-ICO entry is an error
// rather than something to support speculatively.
func decodeICO(b []byte) ([]image.Image, error) {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:]) != 1 {
		return nil, fmt.Errorf("favicon: not an .ico file")
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	imgs := make([]image.Image, 0, n)
	for i := 0; i < n; i++ {
		e := 6 + 16*i
		if len(b) < e+16 {
			return nil, fmt.Errorf("favicon: truncated directory")
		}
		size := int(binary.LittleEndian.Uint32(b[e+8:]))
		off := int(binary.LittleEndian.Uint32(b[e+12:]))
		if off < 0 || size < 0 || off+size > len(b) {
			return nil, fmt.Errorf("favicon: entry %d out of bounds", i)
		}
		img, err := png.Decode(bytes.NewReader(b[off : off+size]))
		if err != nil {
			return nil, fmt.Errorf("favicon: entry %d: %w", i, err)
		}
		imgs = append(imgs, img)
	}
	return imgs, nil
}

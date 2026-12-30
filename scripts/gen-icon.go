//go:build ignore

// gen-icon generates plugin/icon.png — the Inraid icon shown by Unraid's
// plugin GUI (Settings → Plugins). Run with: go run scripts/gen-icon.go
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
)

const n = 128

func main() {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	transparent := color.RGBA{0, 0, 0, 0}
	bg := color.RGBA{23, 32, 46, 255}     // deep navy
	fg := color.RGBA{240, 244, 248, 255}  // off-white
	accent := color.RGBA{92, 173, 76, 255} // parity green

	// Rounded-corner tile background.
	const r = 14
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			img.Set(x, y, transparent)
			if inRounded(x, y, r) {
				img.Set(x, y, bg)
			}
		}
	}

	// Serif "I": top bar, stem, bottom bar (vertically centered).
	fill(img, 42, 21, 86, 33, fg)   // top bar
	fill(img, 58, 33, 70, 85, fg)   // stem
	fill(img, 42, 85, 86, 97, fg)   // bottom bar
	// Parity-green accent underline.
	fill(img, 42, 105, 86, 111, accent)

	f, err := os.Create("plugin/icon.png")
	if err != nil {
		log.Fatalf("gen-icon: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		log.Fatalf("gen-icon: %v", err)
	}
	log.Printf("wrote plugin/icon.png (%dx%d)", n, n)
}

// inRounded reports whether (x,y) is inside a square with corner radius r.
func inRounded(x, y, r int) bool {
	// Corners: center of each corner arc.
	cx, cy := r, r
	if x >= n-r {
		cx = n - 1 - r
	}
	if y >= n-r {
		cy = n - 1 - r
	}
	// Inside the straight-edge region.
	if x >= r && x < n-r && y >= r && y < n-r {
		return true
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

// fill paints the inclusive rectangle [x0,y0]..[x1,y1].
func fill(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			img.Set(x, y, c)
		}
	}
}
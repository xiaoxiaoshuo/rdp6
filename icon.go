//go:build ignore

// Run with "go run icon.go" to regenerate the program's Win32 icon.
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

func main() {
	img := image.NewRGBA(image.Rect(0, 0, 512, 512))
	navy := color.RGBA{16, 42, 64, 255}
	mint := color.RGBA{105, 227, 194, 255}
	white := color.RGBA{250, 254, 255, 255}
	round := func(x, y, w, h, r int, c color.RGBA) {
		for j := y; j < y+h; j++ {
			for i := x; i < x+w; i++ {
				if math.Hypot(float64(max(x+r-i, i-(x+w-r), 0)), float64(max(y+r-j, j-(y+h-r), 0))) <= float64(r) {
					img.SetRGBA(i, j, c)
				}
			}
		}
	}
	round(6, 6, 500, 500, 103, navy)
	round(67, 98, 378, 260, 32, white)
	round(94, 125, 324, 206, 10, navy)
	round(239, 347, 34, 56, 6, white)
	round(152, 388, 208, 28, 14, white)
	for _, s := range []int{-1, 1} {
		at := 227 + s*37
		round(160, at-12, 192, 24, 12, mint)
		for k := 0; k <= 33; k++ {
			round(244-s*88+s*k, at-12-s*k, 24, 24, 12, mint)
		}
	}
	out, e := os.Create("app.png")
	if e != nil {
		panic(e)
	}
	defer out.Close()
	if e = png.Encode(out, img); e != nil {
		panic(e)
	}
}

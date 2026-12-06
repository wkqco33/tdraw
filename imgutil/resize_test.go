package imgutil

import (
	"image"
	"image/color"
	"testing"
)

func TestResizeLargeRGBAveragesPremultipliedPixels(t *testing.T) {
	src := image.NewRGBA(image.Rect(10, 20, 138, 148))
	for y := src.Rect.Min.Y; y < src.Rect.Max.Y; y++ {
		for x := src.Rect.Min.X; x < src.Rect.Max.X; x++ {
			if (x+y)%2 == 0 {
				src.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			}
		}
	}
	out := Resize(src, 8, 8).(*image.RGBA)
	if out.Bounds() != image.Rect(0, 0, 8, 8) {
		t.Fatalf("output bounds = %v, want 8x8", out.Bounds())
	}
	for y := range 8 {
		for x := range 8 {
			c := out.RGBAAt(x, y)
			if c.R < 126 || c.R > 129 || c.A != c.R || c.G != 0 || c.B != 0 {
				t.Fatalf("pixel (%d,%d) = %v, want half-transparent red", x, y, c)
			}
		}
	}
}

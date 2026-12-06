package imgutil

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadResizedGIFPreservesComposition(t *testing.T) {
	palette := color.Palette{color.Transparent, color.Black, color.White}
	canvas := image.Rect(0, 0, 20, 12)
	black := image.NewPaletted(canvas, palette)
	for i := range black.Pix {
		black.Pix[i] = 1
	}
	whitePatch := image.NewPaletted(image.Rect(2, 2, 18, 10), palette)
	for i := range whitePatch.Pix {
		whitePatch.Pix[i] = 2
	}
	transparentPatch := image.NewPaletted(image.Rect(0, 0, 1, 1), palette)
	var encoded bytes.Buffer
	err := gif.EncodeAll(&encoded, &gif.GIF{
		Image: []*image.Paletted{black, whitePatch, transparentPatch, whitePatch, transparentPatch},
		Delay: []int{3, 4, 5, 6, 7},
		Disposal: []byte{
			gif.DisposalNone, gif.DisposalPrevious, gif.DisposalNone,
			gif.DisposalBackground, gif.DisposalNone,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "disposal.gif")
	if err := os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	original, err := LoadGIFReader(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if original.Frames[1].At(10, 6) == original.Frames[2].At(10, 6) {
		t.Fatal("disposal previous did not restore the canvas")
	}
	if _, _, _, alpha := original.Frames[4].At(10, 6).RGBA(); alpha != 0 {
		t.Fatal("disposal background did not clear the frame rectangle")
	}
	resized, err := LoadResizedGIF(context.Background(), path, 10, 6)
	if err != nil {
		t.Fatal(err)
	}
	if resized.Width != canvas.Dx() || resized.Height != canvas.Dy() {
		t.Errorf("source metadata is %dx%d, want %v", resized.Width, resized.Height, canvas)
	}
	if !slices.Equal(resized.Delays, original.Delays) || len(resized.Frames) != len(original.Frames) {
		t.Fatalf("frame count or delays changed: %v, %v", len(resized.Frames), resized.Delays)
	}
	for i, got := range resized.Frames {
		want := Resize(original.Frames[i], 10, 6).(*image.RGBA)
		if got.Bounds() != want.Bounds() || !bytes.Equal(got.(*image.RGBA).Pix, want.Pix) {
			t.Errorf("resized frame %d differs from full-size composition then resize", i)
		}
	}
}

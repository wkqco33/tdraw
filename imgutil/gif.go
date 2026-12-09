package imgutil

import (
	"context"
	"fmt"
	"image"
	"image/gif"
	"io"
	"os"
	"time"

	"golang.org/x/image/draw"
)

// GIFAnim holds the composited frames, delays, and source canvas dimensions.
type GIFAnim struct {
	Frames []image.Image
	Delays []time.Duration
	Width  int
	Height int
}

// LoadGIF loads and composites all frames of a GIF at their original size.
func LoadGIF(path string) (*GIFAnim, error) {
	return LoadGIFContext(context.Background(), path)
}

// LoadGIFContext loads full-size GIF frames and observes cancellation.
func LoadGIFContext(ctx context.Context, path string) (*GIFAnim, error) {
	return loadGIFFile(ctx, path, 0, 0)
}

// LoadResizedGIF loads GIF frames and scales each composited canvas into the
// target dimensions as it is produced, retaining the source canvas dimensions.
func LoadResizedGIF(ctx context.Context, path string, targetW, targetH int) (*GIFAnim, error) {
	if targetW <= 0 || targetH <= 0 {
		return nil, fmt.Errorf("GIF 출력 크기는 양수여야 합니다: %d x %d", targetW, targetH)
	}
	return loadGIFFile(ctx, path, targetW, targetH)
}

func loadGIFFile(ctx context.Context, path string, targetW, targetH int) (*GIFAnim, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "-" {
		return runWithContext(ctx, func() (*GIFAnim, error) {
			return loadGIFReader(ctx, os.Stdin, targetW, targetH)
		})
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("파일 열기 실패: %w", err)
	}
	defer f.Close()
	return loadGIFReader(ctx, f, targetW, targetH)
}

// LoadGIFReaderContext loads full-size GIF frames and returns on cancellation.
func LoadGIFReaderContext(ctx context.Context, r io.Reader) (*GIFAnim, error) {
	return runWithContext(ctx, func() (*GIFAnim, error) {
		return loadGIFReader(ctx, r, 0, 0)
	})
}

// LoadGIFReader loads and composites full-size GIF frames from r.
func LoadGIFReader(r io.Reader) (*GIFAnim, error) {
	return loadGIFReader(context.Background(), r, 0, 0)
}

// LoadResizedGIFReader loads GIF frames from r and scales each composited
// canvas into the target dimensions as it is produced, observing ctx cancellation.
func LoadResizedGIFReader(ctx context.Context, r io.Reader, targetW, targetH int) (*GIFAnim, error) {
	if targetW <= 0 || targetH <= 0 {
		return nil, fmt.Errorf("GIF 출력 크기는 양수여야 합니다: %d x %d", targetW, targetH)
	}
	return runWithContext(ctx, func() (*GIFAnim, error) {
		return loadGIFReader(ctx, r, targetW, targetH)
	})
}

func loadGIFReader(ctx context.Context, r io.Reader, targetW, targetH int) (*GIFAnim, error) {
	g, err := gif.DecodeAll(r)
	if err != nil {
		return nil, fmt.Errorf("GIF 디코딩 실패: %w", err)
	}
	if len(g.Image) == 0 {
		return nil, fmt.Errorf("GIF에 프레임이 없습니다")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	w, h := g.Config.Width, g.Config.Height
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	var backup *image.RGBA
	anim := &GIFAnim{
		Frames: make([]image.Image, 0, len(g.Image)),
		Delays: make([]time.Duration, 0, len(g.Image)),
		Width:  w,
		Height: h,
	}

	for i, src := range g.Image {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		region := src.Bounds()
		disposal := g.Disposal[i]
		if disposal == gif.DisposalPrevious {
			if backup == nil {
				backup = image.NewRGBA(canvas.Bounds())
			}
			draw.Draw(backup, region, canvas, region.Min, draw.Src)
		}

		draw.Draw(canvas, region, src, region.Min, draw.Over)
		g.Image[i] = nil

		var frame image.Image = canvas
		if targetW > 0 {
			frame = Resize(canvas, targetW, targetH)
		}
		if frame == canvas {
			snapshot := image.NewRGBA(canvas.Bounds())
			draw.Copy(snapshot, image.Point{}, canvas, canvas.Bounds(), draw.Src, nil)
			frame = snapshot
		}
		anim.Frames = append(anim.Frames, frame)

		delay := time.Duration(g.Delay[i]) * 10 * time.Millisecond
		if delay <= 0 {
			delay = 100 * time.Millisecond
		}
		anim.Delays = append(anim.Delays, delay)

		switch disposal {
		case gif.DisposalBackground:
			draw.Draw(canvas, region, image.Transparent, image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			draw.Draw(canvas, region, backup, region.Min, draw.Src)
		}
	}

	return anim, nil
}

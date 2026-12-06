package imgutil

import (
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	_ "github.com/wkqco33/tdraw/pnm" // PBM/PGM/PPM (P1-P6)
)

type ImageInfo struct {
	Path   string
	Format string
	Width  int
	Height int
	Image  image.Image
}

// ImageConfig는 픽셀 데이터 없이 포맷과 크기 메타데이터만 담는다.
type ImageConfig struct {
	Path   string
	Format string
	Width  int
	Height int
}

// LoadConfig는 전체 픽셀을 디코딩하지 않고 헤더에서 포맷과 크기만 빠르게 읽는다.
func LoadConfig(path string) (*ImageConfig, error) {
	var r io.Reader
	name := path
	if path == "-" {
		r = os.Stdin
		name = "<stdin>"
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("파일 열기 실패: %w", err)
		}
		defer f.Close()
		r = f
	}

	cfg, format, err := image.DecodeConfig(r)
	if err != nil {
		return nil, fmt.Errorf("이미지 설정 디코딩 실패: %w", err)
	}
	return &ImageConfig{
		Path:   name,
		Format: format,
		Width:  cfg.Width,
		Height: cfg.Height,
	}, nil
}

func Load(path string) (*ImageInfo, error) {
	var r io.Reader
	name := path
	if path == "-" {
		r = os.Stdin
		name = "<stdin>"
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("파일 열기 실패: %w", err)
		}
		defer f.Close()
		r = f
	}
	return LoadReader(r, name)
}

// LoadReader는 io.Reader에서 이미지를 읽어 디코딩한다.
func LoadReader(r io.Reader, name string) (*ImageInfo, error) {
	img, format, err := image.Decode(r)
	if err != nil {
		return nil, fmt.Errorf("이미지 디코딩 실패: %w", err)
	}

	bounds := img.Bounds()
	return &ImageInfo{
		Path:   name,
		Format: format,
		Width:  bounds.Dx(),
		Height: bounds.Dy(),
		Image:  img,
	}, nil
}

// LoadContext는 이미지 파일 또는 표준 입력을 읽는다. stdin 디코딩은 ctx 취소 시 호출자에게 즉시 반환한다.
// stdin 디코더는 취소 불가능한 Read에서 대기할 수 있으므로 백그라운드에서 실행한다.
func LoadContext(ctx context.Context, path string) (*ImageInfo, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if path != "-" {
		return Load(path)
	}
	return LoadReaderContext(ctx, os.Stdin, "<stdin>")
}

// LoadReaderContext는 io.Reader에서 이미지를 읽고 ctx 취소 시 반환한다.
func LoadReaderContext(ctx context.Context, r io.Reader, name string) (*ImageInfo, error) {
	return runWithContext(ctx, func() (*ImageInfo, error) {
		return LoadReader(r, name)
	})
}

func runWithContext[T any](ctx context.Context, decode func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	ch := make(chan result, 1)
	go func() {
		value, err := decode()
		ch <- result{value: value, err: err}
	}()

	select {
	case res := <-ch:
		return res.value, res.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// Resize는 이미지를 비율을 유지하며 targetW x targetH 로 리사이즈한다.
// targetH는 반블록 렌더링 기준으로 픽셀 높이 (터미널 행 * 2).
func Resize(src image.Image, targetW, targetH int) image.Image {
	srcBounds := src.Bounds()
	srcW := srcBounds.Dx()
	srcH := srcBounds.Dy()

	// 비율 유지
	scaleW := float64(targetW) / float64(srcW)
	scaleH := float64(targetH) / float64(srcH)
	scale := scaleW
	if scaleH < scale {
		scale = scaleH
	}

	newW := int(float64(srcW) * scale)
	newH := int(float64(srcH) * scale)
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	// 높이는 짝수 필요 (반블록: 2픽셀 = 1행)
	if newH%2 != 0 {
		newH++
	}

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	if rgba, ok := src.(*image.RGBA); ok {
		// Average large source regions before bilinear interpolation so small
		// details still contribute to the result.
		if reduction := min(srcW/newW, srcH/newH); reduction >= 8 {
			src = reduceRGBA(rgba, srcW/(reduction/2), srcH/(reduction/2))
		}
	}
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}

func reduceRGBA(src *image.RGBA, width, height int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	srcW, srcH := src.Rect.Dx(), src.Rect.Dy()
	partition := func(i, source, target int) int {
		return int(int64(i) * int64(source) / int64(target))
	}
	for y := range height {
		top, bottom := partition(y, srcH, height), partition(y+1, srcH, height)
		for x := range width {
			left, right := partition(x, srcW, width), partition(x+1, srcW, width)
			var r, g, b, a uint64
			for row := top; row < bottom; row++ {
				pixels := src.Pix[row*src.Stride+4*left : row*src.Stride+4*right]
				for i := 0; i < len(pixels); i += 4 {
					pixel := pixels[i : i+4]
					r += uint64(pixel[0])
					g += uint64(pixel[1])
					b += uint64(pixel[2])
					a += uint64(pixel[3])
				}
			}
			count := uint64(right-left) * uint64(bottom-top)
			pixel := dst.Pix[dst.PixOffset(x, y):][:4]
			pixel[0] = uint8((r + count/2) / count)
			pixel[1] = uint8((g + count/2) / count)
			pixel[2] = uint8((b + count/2) / count)
			pixel[3] = uint8((a + count/2) / count)
		}
	}
	return dst
}

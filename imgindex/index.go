// Package imgindex builds and searches a local image analysis index.
package imgindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wkqco33/tdraw/vision"
)

const descriptionPrompt = "이 이미지를 한 문장으로 설명해줘. 보이는 주요 객체, 장면, 문서 종류를 포함하고 설명만 출력해줘."

// ErrInvalidIndex indicates that a saved index is not readable as index JSON.
var ErrInvalidIndex = errors.New("인덱스 JSON 해석 실패")

// Entry is one indexed image.
type Entry struct {
	Path        string `json:"path"`
	Format      string `json:"format"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Description string `json:"description"`
}

// Index is the persisted image index.
type Index struct {
	Version int     `json:"version"`
	Root    string  `json:"root"`
	Entries []Entry `json:"entries"`
}

// Build scans root and asks the Vision model for one concise description per image.
func Build(ctx context.Context, root string, client vision.Completer, model string, progress func(string)) (*Index, error) {
	return build(ctx, root, func(path string) (Entry, error) {
		return describeImage(ctx, client, model, path, progress)
	})
}

func build(ctx context.Context, root string, describe func(string) (Entry, error)) (*Index, error) {
	idx := &Index{Version: 1, Root: root}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".tdraw" {
				return filepath.SkipDir
			}
			return nil
		}
		if !isImagePath(path) {
			return nil
		}

		entry, err := describe(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		idx.Entries = append(idx.Entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(idx.Entries, func(i, j int) bool { return idx.Entries[i].Path < idx.Entries[j].Path })
	return idx, nil
}

func describeImage(ctx context.Context, client vision.Completer, model, path string, progress func(string)) (Entry, error) {
	info, err := loadImage(path)
	if err != nil {
		return Entry{}, err
	}
	if progress != nil {
		progress(path)
	}
	description, err := vision.AskFile(ctx, client, model, path, descriptionPrompt)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		Path: path, Format: info.Format, Width: info.Width, Height: info.Height,
		Description: strings.TrimSpace(description),
	}, nil
}

// Save writes an index as indented JSON and creates its parent directory.
func (idx *Index) Save(path string) error {
	return saveIndex(path, idx)
}

func saveIndex(path string, idx any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	path, err := indexDestination(path)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".tdraw-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(idx); err != nil {
		return fmt.Errorf("인덱스 JSON 쓰기 실패: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("인덱스 동기화 실패: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("인덱스 파일 닫기 실패: %w", err)
	}
	return os.Rename(file.Name(), path)
}

func indexDestination(path string) (string, error) {
	for range 40 {
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return path, nil
		case err != nil:
			return "", err
		case info.Mode().IsRegular():
			return path, nil
		case info.Mode()&os.ModeSymlink == 0:
			return "", fmt.Errorf("인덱스 저장 경로가 일반 파일이 아닙니다: %s", path)
		}

		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			dir, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				return "", err
			}
			target = dir + string(filepath.Separator) + target
		}
		path = target
	}
	return "", fmt.Errorf("인덱스 저장 경로의 심볼릭 링크를 해석할 수 없습니다: %s", path)
}

// Load reads an index from disk.
func Load(path string) (*Index, error) {
	var idx Index
	if err := readIndex(path, &idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

func readIndex(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidIndex, err)
	}
	return nil
}

func isImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".pgm", ".ppm", ".pbm":
		return true
	default:
		return false
	}
}

func loadImage(path string) (*imageInfo, error) {
	// Keep the index package independent from image.Image storage.
	info, err := load(path)
	if err != nil {
		return nil, err
	}
	return &imageInfo{Format: info.format, Width: info.width, Height: info.height}, nil
}

type imageInfo struct {
	Format        string
	Width, Height int
}

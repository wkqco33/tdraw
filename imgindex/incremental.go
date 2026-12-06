package imgindex

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/wkqco33/tdraw/vision"
)

// BuildOptions describes the model and service identity used to generate image descriptions.
type BuildOptions struct {
	Model    string
	Endpoint string
	Progress func(string)
}

// IncrementalIndex holds an image index together with its private reuse metadata.
type IncrementalIndex struct {
	Index
	cache *indexCache
}

type indexCache struct {
	Root  string            `json:"root"`
	Key   string            `json:"key"`
	Files map[string]string `json:"files"`
}

type indexFile struct {
	Index
	Cache *indexCache `json:"cache,omitempty"`
}

// BuildIncremental reuses descriptions for unchanged files from a compatible previous index.
func BuildIncremental(ctx context.Context, root string, client vision.Completer, options BuildOptions, previous *IncrementalIndex) (*IncrementalIndex, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("인덱스의 절대 경로 확인 실패: %w", err)
	}
	fingerprint := sha256.Sum256(fmt.Appendf(nil, "%q %q %q", options.Endpoint, options.Model, descriptionPrompt))
	cache := &indexCache{
		Root:  absoluteRoot,
		Key:   fmt.Sprintf("%x", fingerprint),
		Files: make(map[string]string),
	}
	reusable := previous.reusableEntries(cache)
	buffer := make([]byte, 32*1024)
	idx, err := build(ctx, root, func(path string) (Entry, error) {
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return Entry{}, err
		}
		signature, info, err := hashImage(path, buffer)
		if err != nil {
			return Entry{}, err
		}
		if err := ctx.Err(); err != nil {
			return Entry{}, err
		}
		if entry, ok := reusable[relativePath]; ok && previous.cache.Files[relativePath] == signature {
			entry.Path = path
			cache.Files[relativePath] = signature
			return entry, nil
		}

		entry, err := describeImage(ctx, client, options.Model, path, options.Progress)
		if err != nil {
			return Entry{}, err
		}
		if err := checkImage(path, info); err != nil {
			return Entry{}, err
		}
		cache.Files[relativePath] = signature
		return entry, nil
	})
	if err != nil {
		return nil, err
	}
	return &IncrementalIndex{Index: *idx, cache: cache}, nil
}

func (idx *IncrementalIndex) reusableEntries(cache *indexCache) map[string]Entry {
	if idx == nil || idx.Version != 1 || idx.cache == nil || idx.cache.Root != cache.Root || idx.cache.Key != cache.Key {
		return nil
	}
	reusable := make(map[string]Entry, len(idx.Entries))
	for _, entry := range idx.Entries {
		if path, err := filepath.Rel(idx.Root, entry.Path); err == nil {
			if _, ok := idx.cache.Files[path]; ok {
				reusable[path] = entry
			}
		}
	}
	return reusable
}

func hashImage(path string, buffer []byte) (string, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("일반 이미지 파일이 아닙니다")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()

	digest := sha256.New()
	// Hide File.WriteTo so CopyBuffer reuses the buffer across images.
	if _, err := io.CopyBuffer(digest, struct{ io.Reader }{file}, buffer); err != nil {
		return "", nil, err
	}
	if err := checkImage(path, info); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), info, nil
}

func checkImage(path string, before os.FileInfo) error {
	current, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, current) || before.Size() != current.Size() || !before.ModTime().Equal(current.ModTime()) {
		return fmt.Errorf("인덱싱 중 이미지 파일이 변경되었습니다")
	}
	return nil
}

// LoadIncremental reads saved descriptions and optional reuse metadata.
func LoadIncremental(path string) (*IncrementalIndex, error) {
	var file indexFile
	if err := readIndex(path, &file); err != nil {
		return nil, err
	}
	return &IncrementalIndex{Index: file.Index, cache: file.Cache}, nil
}

// Save writes the index and its reuse metadata together.
func (idx *IncrementalIndex) Save(path string) error {
	return saveIndex(path, indexFile{Index: idx.Index, Cache: idx.cache})
}

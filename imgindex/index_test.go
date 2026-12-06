package imgindex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	llm "github.com/wkqco33/LLM_client_go"
)

type fakeCompleter struct{}

func (fakeCompleter) Complete(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "터미널 오류 화면"}}}}, nil
}

type countingCompleter struct {
	calls int
	err   error
}

func (c *countingCompleter) Complete(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	return fakeCompleter{}.Complete(ctx, req)
}

func TestBuildIncremental(t *testing.T) {
	root := t.TempDir()
	writePNM := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writePNM("a.pgm", "P2\n1 1\n255\n0\n")
	writePNM("b.pgm", "P2\n1 1\n255\n0\n")

	client := &countingCompleter{}
	options := BuildOptions{Model: "llava", Endpoint: "http://user:secret@localhost:11434/v1"}
	build := func(previous *IncrementalIndex, wantCalls int) *IncrementalIndex {
		t.Helper()
		client.calls = 0
		idx, err := BuildIncremental(context.Background(), root, client, options, previous)
		if err != nil {
			t.Fatal(err)
		}
		if client.calls != wantCalls {
			t.Fatalf("model requests = %d, want %d", client.calls, wantCalls)
		}
		return idx
	}
	first := build(nil, 2)
	indexPath := filepath.Join(root, ".tdraw", "index.json")
	if err := first.Save(indexPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(options.Endpoint)) || bytes.Contains(data, []byte("secret")) {
		t.Fatal("index contains endpoint credentials")
	}
	loaded, err := LoadIncremental(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if regular, err := Load(indexPath); err != nil || !reflect.DeepEqual(regular, &first.Index) {
		t.Fatalf("legacy Load = %+v, %v", regular, err)
	}
	build(loaded, 0)

	modifiedPath := filepath.Join(root, "a.pgm")
	info, err := os.Stat(modifiedPath)
	if err != nil {
		t.Fatal(err)
	}
	writePNM("a.pgm", "P2\n1 1\n255\n1\n")
	if err := os.Chtimes(modifiedPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	loaded = build(loaded, 1)
	build(loaded, 0)

	writePNM("a.pgm", "P2\n1 1\n255\n2\n")
	modified := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(modifiedPath, modified, modified); err != nil {
		t.Fatal(err)
	}
	loaded = build(loaded, 1)
	if err := build(loaded, 0).Index.Save(indexPath); err != nil {
		t.Fatal(err)
	}
	legacy, err := LoadIncremental(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	build(legacy, 2)
	if err := first.Save(indexPath); err != nil {
		t.Fatal(err)
	}

	writePNM("a.pgm", "P2\n1 1\n255\n100\n")
	if err := os.Remove(filepath.Join(root, "b.pgm")); err != nil {
		t.Fatal(err)
	}
	writePNM("c.pgm", "P2\n1 1\n255\n0\n")
	updated := build(loaded, 2)
	if len(updated.Entries) != 2 || filepath.Base(updated.Entries[0].Path) != "a.pgm" || filepath.Base(updated.Entries[1].Path) != "c.pgm" {
		t.Fatalf("unexpected entries: %+v", updated.Entries)
	}
	options.Endpoint = "http://localhost:1234/v1"
	updated = build(updated, 2)
	options.Model = "another-model"
	build(updated, 2)

	requestErr := errors.New("model unavailable")
	client.err = requestErr
	if _, err := BuildIncremental(context.Background(), root, client, options, updated); !errors.Is(err, requestErr) {
		t.Fatalf("expected inference failure, got %v", err)
	}
	after, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, after) {
		t.Fatal("failed build changed the previous index")
	}
}

func TestSaveKeepsPreviousIndexOnEncodeFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.json")
	original := &Index{Version: 1, Root: "pictures"}
	if err := original.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := saveIndex(path, make(chan int)); err == nil {
		t.Fatal("expected JSON encoding failure")
	}
	loaded, err := Load(path)
	if err != nil || !reflect.DeepEqual(loaded, original) {
		t.Fatalf("previous index = %+v, %v", loaded, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary index left behind: %v, %v", files, err)
	}
}

func TestSearchLimitPreservesRanking(t *testing.T) {
	idx := &Index{Entries: []Entry{
		{Path: "z", Description: "cat sofa"},
		{Path: "a", Description: "cat"},
		{Path: "b", Description: "sofa cat"},
		{Path: "b", Description: "CAT SOFA"},
		{Path: "c", Description: "sofa"},
	}}
	want := []Entry{idx.Entries[2], idx.Entries[3], idx.Entries[0], idx.Entries[1], idx.Entries[4]}
	for _, limit := range []int{-1, 0, 1, 2, 5, 6} {
		count := len(want)
		if limit > 0 && limit < count {
			count = limit
		}
		if got := idx.Search("cat sofa", limit); !reflect.DeepEqual(got, want[:count]) {
			t.Errorf("limit %d: Search = %+v, want %+v", limit, got, want[:count])
		}
	}
}

func TestIndexSearchAndRoundTrip(t *testing.T) {
	idx := &Index{
		Version: 1,
		Root:    "photos",
		Entries: []Entry{
			{Path: "photos/error.png", Description: "터미널 오류 화면"},
			{Path: "photos/cat.jpg", Description: "소파 위의 고양이"},
		},
	}
	path := t.TempDir() + "/nested/index.json"
	if err := idx.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	results := loaded.Search("고양이", 10)
	if len(results) != 1 || results[0].Path != "photos/cat.jpg" {
		t.Fatalf("unexpected search results: %+v", results)
	}
}

func TestBuildSkipsIndexDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/.tdraw", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/.tdraw/ignored.png", []byte("not used"), 0600); err != nil {
		t.Fatal(err)
	}
	idx, err := Build(context.Background(), root, fakeCompleter{}, "llava", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 0 {
		t.Fatalf("expected empty index, got %+v", idx.Entries)
	}
}

func TestBuildWithRealImages(t *testing.T) {
	root := t.TempDir()
	pngPath := root + "/test.png"
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Write simple 1x1 PNG
	pngData := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, // PNG header
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, // IHDR
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41, // IDAT
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, // IEND
		0x42, 0x60, 0x82,
	}
	if _, err := f.Write(pngData); err != nil {
		t.Fatal(err)
	}
	f.Close()

	idx, err := Build(context.Background(), root, fakeCompleter{}, "llava", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(idx.Entries))
	}
	if idx.Entries[0].Width != 1 || idx.Entries[0].Height != 1 || idx.Entries[0].Format != "png" {
		t.Errorf("unexpected entry: %+v", idx.Entries[0])
	}
}

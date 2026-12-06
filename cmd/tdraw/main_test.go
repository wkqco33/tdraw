package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/wkqco33/tdraw/render"
)

func TestImageTargetSize(t *testing.T) {
	tests := []struct {
		name              string
		width, cols, rows int
		tty, meta         bool
		wantW, wantH      int
	}{
		{"wide terminal with metadata", 0, 240, 30, true, true, 239, 44},
		{"wide terminal without metadata", 0, 240, 30, true, false, 239, 56},
		{"small terminal", 0, 1, 2, true, true, 1, 2},
		{"configured or explicit width", 140, 80, 24, true, true, 140, 560},
		{"redirected output", 0, 80, 24, false, false, 80, 320},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, h := imageTargetSize(tt.width, tt.cols, tt.rows, tt.tty, tt.meta)
			if w != tt.wantW || h != tt.wantH {
				t.Fatalf("imageTargetSize = %dx%d, want %dx%d", w, h, tt.wantW, tt.wantH)
			}
		})
	}
}

func TestImageMetadataFits(t *testing.T) {
	for _, tt := range []struct {
		name       string
		cols, rows int
		want       bool
	}{
		{"photo.png", 40, 12, true},
		{"길어서터미널너비를넘어가는이미지파일이름입니다.png", 40, 12, false},
		{"an-image-name-that-would-wrap-the-metadata-box.png", 40, 12, false},
		{"two\nlines.gif", 80, 24, false},
		{"photo.png", 36, 12, false},
		{"photo.png", 80, 8, false},
	} {
		if got := imageMetadataFits(tt.name, tt.cols, tt.rows); got != tt.want {
			t.Errorf("imageMetadataFits(%q, %d, %d) = %v, want %v", tt.name, tt.cols, tt.rows, got, tt.want)
		}
	}
}

func TestValidateImageInputsRejectsInteractiveStdin(t *testing.T) {
	err := validateImageInputs([]string{"-"}, true)
	if err == nil || !errors.Is(err, errUsage) {
		t.Fatalf("expected errUsage for interactive stdin, got %v", err)
	}

	if err := validateImageInputs([]string{"image.png", "-"}, false); err != nil {
		t.Fatalf("piped stdin should be accepted: %v", err)
	}
}

func TestParseColorMode(t *testing.T) {
	tests := []struct {
		input string
		want  render.ColorMode
	}{
		{"256", render.Color256},
		{"gray", render.ColorGray},
		{"grey", render.ColorGray},
		{"truecolor", render.ColorTruecolor},
		{"unknown", render.ColorTruecolor},
	}

	for _, tt := range tests {
		got := parseColorMode(tt.input)
		if got != tt.want {
			t.Errorf("parseColorMode(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestValidateColorMode(t *testing.T) {
	valid := []string{"truecolor", "TRUECOLOR", "256", "gray", "GRAY", "grey"}
	for _, v := range valid {
		if err := validateColorMode(v); err != nil {
			t.Errorf("validateColorMode(%q) unexpectedly returned error: %v", v, err)
		}
	}

	invalid := []string{"invalid", "16", "cmyk"}
	for _, inv := range invalid {
		if err := validateColorMode(inv); err == nil {
			t.Errorf("validateColorMode(%q) expected error, got nil", inv)
		}
	}
}

func TestEnvOrDefault(t *testing.T) {
	t.Setenv("TDRAW_TEST_VAR", "configured_value")
	if got := envOrDefault("TDRAW_TEST_VAR", "fallback"); got != "configured_value" {
		t.Errorf("expected configured_value, got %s", got)
	}

	if got := envOrDefault("TDRAW_NONEXISTENT_VAR", "fallback"); got != "fallback" {
		t.Errorf("expected fallback, got %s", got)
	}
}

func TestSubcommandUsageErrors(t *testing.T) {
	// Ask without args
	var model, url string
	var jsonOut bool
	askCmd := newAskCommand(&model, &url, &jsonOut)
	err := askCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for ask without args, got %v", err)
	}

	// Agent without args
	agentCmd := newAgentCommand(&model, &url, &jsonOut)
	err = agentCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for agent without args, got %v", err)
	}

	// OCR without args
	ocrCmd := newOCRCommand(&model, &url, &jsonOut)
	err = ocrCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for ocr without args, got %v", err)
	}

	// Index without args
	var out string
	indexCmd := newIndexCommand(&model, &url, &out)
	err = indexCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for index without args, got %v", err)
	}

	// Find without args
	var limit int
	findCmd := newFindCommand(&out, &limit, &jsonOut)
	err = findCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for find without args, got %v", err)
	}

	// Config without args
	configCmd := newConfigCommand()
	err = configCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for config without args, got %v", err)
	}

	// Config get without args
	getCmd := newConfigGetCommand()
	err = getCmd.Execute([]string{})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for config get without args, got %v", err)
	}

	// Config set with insufficient args
	setCmd := newConfigSetCommand()
	err = setCmd.Execute([]string{"only_one_arg"})
	if err == nil || !errors.Is(err, errUsage) {
		t.Errorf("expected errUsage for config set with 1 arg, got %v", err)
	}
}

func TestConfigSubcommands(t *testing.T) {
	tempConfig := filepath.Join(t.TempDir(), "tdraw_test_cfg.json")
	t.Setenv("TDRAW_CONFIG", tempConfig)

	// 1. path
	pathCmd := newConfigPathCommand()
	if err := pathCmd.Execute([]string{}); err != nil {
		t.Fatalf("config path failed: %v", err)
	}

	// 2. init
	initCmd := newConfigInitCommand()
	if err := initCmd.Execute([]string{}); err != nil {
		t.Fatalf("config init failed: %v", err)
	}

	// 3. init again without force (should fail with errFailed)
	initCmd2 := newConfigInitCommand()
	if err := initCmd2.Execute([]string{}); err == nil || !errors.Is(err, errFailed) {
		t.Fatalf("expected errFailed for init duplicate without force, got %v", err)
	}

	// 4. init with force
	initCmd3 := newConfigInitCommand()
	if err := initCmd3.Execute([]string{"-f"}); err != nil {
		t.Fatalf("config init -f failed: %v", err)
	}

	// 5. show
	showCmd := newConfigShowCommand()
	if err := showCmd.Execute([]string{}); err != nil {
		t.Fatalf("config show failed: %v", err)
	}

	// 6. set valid key
	setCmd := newConfigSetCommand()
	if err := setCmd.Execute([]string{"ai.model", "my-vision-model"}); err != nil {
		t.Fatalf("config set ai.model failed: %v", err)
	}

	// 7. get valid key
	getCmd := newConfigGetCommand()
	if err := getCmd.Execute([]string{"ai.model"}); err != nil {
		t.Fatalf("config get ai.model failed: %v", err)
	}

	// 8. set invalid key
	setCmd2 := newConfigSetCommand()
	if err := setCmd2.Execute([]string{"nonexistent.key", "value"}); err == nil || !errors.Is(err, errFailed) {
		t.Fatalf("expected errFailed for invalid key set, got %v", err)
	}

	// 9. get invalid key
	getCmd2 := newConfigGetCommand()
	if err := getCmd2.Execute([]string{"nonexistent.key"}); err == nil || !errors.Is(err, errFailed) {
		t.Fatalf("expected errFailed for invalid key get, got %v", err)
	}
}

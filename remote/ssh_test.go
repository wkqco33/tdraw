package remote

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestQuotePOSIXPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty path", input: "", wantErr: true},
		{name: "nul byte", input: "/tmp/a\x00b.png", wantErr: true},
		{name: "tilde only", input: "~", want: `"$HOME"`},
		{name: "tilde subpath", input: "~/maps/floor 1.pgm", want: `"$HOME"/'maps/floor 1.pgm'`},
		{name: "tilde with quote", input: "~/a'b.png", want: `"$HOME"/'a'\''b.png'`},
		{name: "simple absolute", input: "/var/img/test.png", want: "'/var/img/test.png'"},
		{name: "single quotes", input: "/tmp/it's.png", want: `'/tmp/it'\''s.png'`},
		{name: "shell injection semicolon", input: "/tmp/a; id", want: "'/tmp/a; id'"},
		{name: "shell injection subshell", input: "/tmp/$(whoami).png", want: "'/tmp/$(whoami).png'"},
		{name: "shell injection backticks", input: "/tmp/`id`.png", want: "'/tmp/`id`.png'"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := QuotePOSIXPath(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("QuotePOSIXPath(%q) expected error, got %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("QuotePOSIXPath(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Errorf("QuotePOSIXPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestBuildRemoteCatCommand_ActualShellSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh test requires Unix")
	}

	homeDir := t.TempDir()
	markerFile := filepath.Join(homeDir, "PWNED")

	cases := []struct {
		name       string
		relPath    string
		remotePath string
		content    string
	}{
		{
			name:       "spaces and quotes",
			relPath:    "my 'quoted' image.png",
			remotePath: filepath.Join(homeDir, "my 'quoted' image.png"),
			content:    "content-spaces-quotes",
		},
		{
			name:       "semicolon injection",
			relPath:    "a; touch " + filepath.Base(markerFile),
			remotePath: filepath.Join(homeDir, "a; touch "+filepath.Base(markerFile)),
			content:    "content-semicolon",
		},
		{
			name:       "subshell and backtick injection",
			relPath:    "$(touch PWNED)`touch PWNED`.png",
			remotePath: filepath.Join(homeDir, "$(touch PWNED)`touch PWNED`.png"),
			content:    "content-subshell",
		},
		{
			name:       "tilde expansion with tricky filename",
			relPath:    "sub dir/a'b $(echo no).pgm",
			remotePath: "~/sub dir/a'b $(echo no).pgm",
			content:    "content-tilde",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fullPath := filepath.Join(homeDir, tc.relPath)
			if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			if err := os.WriteFile(fullPath, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			remoteCmd, err := BuildRemoteCatCommand(tc.remotePath)
			if err != nil {
				t.Fatalf("BuildRemoteCatCommand: %v", err)
			}

			cmd := exec.Command("sh", "-c", remoteCmd)
			cmd.Env = []string{"HOME=" + homeDir, "PATH=" + os.Getenv("PATH")}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("sh -c %q failed: %v (output: %s)", remoteCmd, err, string(out))
			}
			if string(out) != tc.content {
				t.Errorf("output = %q, want %q", string(out), tc.content)
			}
			if _, err := os.Stat(markerFile); err == nil {
				t.Fatalf("shell injection occurred: marker file %s was created", markerFile)
			}
		})
	}
}

func TestSSHFetcher_BuildArgs(t *testing.T) {
	t.Parallel()

	f := NewSSHFetcher(SSHOptions{
		ConnectTimeout: 15 * time.Second,
	})
	args, err := f.BuildArgs(Target{
		User: "robot",
		Host: "192.168.1.10",
		Port: "2222",
		Path: "~/map.pgm",
	})
	if err != nil {
		t.Fatalf("BuildArgs error: %v", err)
	}

	want := []string{
		"-T",
		"-o", "ConnectTimeout=15",
		"-o", "BatchMode=yes",
		"-p", "2222",
		"--",
		"robot@192.168.1.10",
		`cat -- "$HOME"/'map.pgm'`,
	}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Errorf("args[%d] = %q, want %q", i, args[i], want[i])
		}
	}

	// DisableBatchMode omits BatchMode=yes, and sub-second timeout clamps to 1.
	fNoBatch := NewSSHFetcher(SSHOptions{
		ConnectTimeout:   200 * time.Millisecond,
		DisableBatchMode: true,
	})
	args2, err := fNoBatch.BuildArgs(Target{
		Host: "srv",
		Path: "/tmp/a.png",
	})
	if err != nil {
		t.Fatalf("BuildArgs (no batch) error: %v", err)
	}
	want2 := []string{
		"-T",
		"-o", "ConnectTimeout=1",
		"--",
		"srv",
		"cat -- '/tmp/a.png'",
	}
	if len(args2) != len(want2) {
		t.Fatalf("args2 = %#v, want %#v", args2, want2)
	}
	for i := range want2 {
		if args2[i] != want2[i] {
			t.Errorf("args2[%d] = %q, want %q", i, args2[i], want2[i])
		}
	}
}

func TestSSHFetcher_BuildArgs_RejectsOptionInjection(t *testing.T) {
	t.Parallel()

	f := NewSSHFetcher(SSHOptions{})
	badTargets := []Target{
		{Host: "-oProxyCommand=evil", Path: "/tmp/a.png"},
		{User: "-evil", Host: "robot", Path: "/tmp/a.png"},
		{Host: "", Path: "/tmp/a.png"},
		{Host: "robot", Port: "99999", Path: "/tmp/a.png"},
		{Host: "robot", Path: ""},
	}
	for _, tgt := range badTargets {
		if _, err := f.BuildArgs(tgt); err == nil {
			t.Errorf("BuildArgs(%+v) expected error, got nil", tgt)
		}
	}
}

func writeFakeSSH(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake sh binary test requires Unix")
	}
	p := filepath.Join(t.TempDir(), "fake-ssh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	return p
}

func TestSSHFetcher_Open_Success(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	fakeSSH := writeFakeSSH(t, `printf '%s\n' "$@" > "`+argsFile+`"; printf 'PNGDATA-12345'`)

	f := NewSSHFetcher(SSHOptions{
		Binary:         fakeSSH,
		ConnectTimeout: 5 * time.Second,
	})
	rc, err := f.Open(context.Background(), Target{
		User: "seoyc",
		Host: "robot1",
		Path: "/tmp/img.png",
	})
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	if string(data) != "PNGDATA-12345" {
		t.Errorf("data = %q, want %q", string(data), "PNGDATA-12345")
	}

	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args file: %v", err)
	}
	if !strings.Contains(string(rawArgs), "seoyc@robot1") || !strings.Contains(string(rawArgs), "cat -- '/tmp/img.png'") {
		t.Errorf("unexpected args passed to ssh:\n%s", string(rawArgs))
	}
}

func TestSSHFetcher_Open_NonZeroExitPropagatesStderr(t *testing.T) {
	fakeSSH := writeFakeSSH(t, `echo "cat: /no/such.png: No such file or directory" >&2; exit 1`)

	f := NewSSHFetcher(SSHOptions{Binary: fakeSSH})
	rc, err := f.Open(context.Background(), Target{Host: "robot1", Path: "/no/such.png"})
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	defer rc.Close()

	_, err = io.ReadAll(rc)
	if err == nil {
		t.Fatalf("expected error on non-zero ssh exit, got nil")
	}
	if !strings.Contains(err.Error(), "No such file or directory") {
		t.Errorf("error = %q, want stderr details", err.Error())
	}
}

func TestSSHFetcher_Open_BatchModeAuthHint(t *testing.T) {
	fakeSSH := writeFakeSSH(t, `echo "Permission denied (publickey)." >&2; exit 255`)

	f := NewSSHFetcher(SSHOptions{Binary: fakeSSH})
	rc, err := f.Open(context.Background(), Target{User: "alice", Host: "robot1", Path: "/tmp/a.png"})
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	defer rc.Close()

	_, err = io.ReadAll(rc)
	if err == nil {
		t.Fatalf("expected auth error, got nil")
	}
	if !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("error = %q, want Permission denied", err.Error())
	}
	if !strings.Contains(err.Error(), "ssh-agent") {
		t.Errorf("error = %q, want ssh-agent hint", err.Error())
	}
}

func TestSSHFetcher_Open_MaxBytesLimit(t *testing.T) {
	fakeSSH := writeFakeSSH(t, `printf '0123456789ABCDEF'`)

	// Exact boundary (16 bytes) succeeds.
	fExact := NewSSHFetcher(SSHOptions{Binary: fakeSSH, MaxBytes: 16})
	rc, err := fExact.Open(context.Background(), Target{Host: "robot1", Path: "/tmp/a.png"})
	if err != nil {
		t.Fatalf("Open exact error: %v", err)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll exact error: %v", err)
	}
	_ = rc.Close()
	if len(data) != 16 {
		t.Errorf("len(data) = %d, want 16", len(data))
	}

	// Exceeding limit (10 bytes) fails.
	fLimit := NewSSHFetcher(SSHOptions{Binary: fakeSSH, MaxBytes: 10})
	rc2, err := fLimit.Open(context.Background(), Target{Host: "robot1", Path: "/tmp/a.png"})
	if err != nil {
		t.Fatalf("Open limit error: %v", err)
	}
	defer rc2.Close()

	_, err = io.ReadAll(rc2)
	if err == nil {
		t.Fatalf("expected max bytes error, got nil")
	}
	if !strings.Contains(err.Error(), "10") {
		t.Errorf("error = %q, want limit info", err.Error())
	}
}

func TestSSHFetcher_Open_ContextCancel(t *testing.T) {
	fakeSSH := writeFakeSSH(t, `exec sleep 10`)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	f := NewSSHFetcher(SSHOptions{Binary: fakeSSH})
	rc, err := f.Open(ctx, Target{Host: "robot1", Path: "/tmp/slow.png"})
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	defer rc.Close()

	_, err = io.ReadAll(rc)
	if err == nil {
		t.Fatalf("expected error on context cancellation, got nil")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("cancellation took too long: %v", elapsed)
	}
}

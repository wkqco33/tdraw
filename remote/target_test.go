package remote

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTargetMethods(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		target      Target
		wantAddr    string
		wantDisplay string
		wantExt     string
	}{
		{
			name:        "with user",
			target:      Target{User: "robot", Host: "10.0.0.5", Path: "/var/maps/floor1.pgm"},
			wantAddr:    "robot@10.0.0.5",
			wantDisplay: "10.0.0.5:floor1.pgm",
			wantExt:     ".pgm",
		},
		{
			name:        "without user",
			target:      Target{Host: "myhost", Path: "~/images/photo.png"},
			wantAddr:    "myhost",
			wantDisplay: "myhost:photo.png",
			wantExt:     ".png",
		},
		{
			name:        "no extension",
			target:      Target{User: "alice", Host: "srv", Port: "2222", Path: "/tmp/README"},
			wantAddr:    "alice@srv",
			wantDisplay: "srv:README",
			wantExt:     "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.target.Address(); got != tc.wantAddr {
				t.Errorf("Address() = %q, want %q", got, tc.wantAddr)
			}
			if got := tc.target.DisplayName(); got != tc.wantDisplay {
				t.Errorf("DisplayName() = %q, want %q", got, tc.wantDisplay)
			}
			if got := tc.target.Ext(); got != tc.wantExt {
				t.Errorf("Ext() = %q, want %q", got, tc.wantExt)
			}
		})
	}
}

func TestParseTarget_ValidRemote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		arg  string
		want Target
	}{
		{
			name: "scp host and absolute path",
			arg:  "robot:/var/maps/map.pgm",
			want: Target{Host: "robot", Path: "/var/maps/map.pgm"},
		},
		{
			name: "scp user host and tilde path",
			arg:  "seoyc@cloid1:~/captures/cam0.png",
			want: Target{User: "seoyc", Host: "cloid1", Path: "~/captures/cam0.png"},
		},
		{
			name: "scp relative path",
			arg:  "host:image.jpg",
			want: Target{Host: "host", Path: "image.jpg"},
		},
		{
			name: "scp path with colons",
			arg:  "host:/tmp/2026:12:09.png",
			want: Target{Host: "host", Path: "/tmp/2026:12:09.png"},
		},
		{
			name: "ssh url full",
			arg:  "ssh://alice@example.com:2222/var/img/test.webp",
			want: Target{User: "alice", Host: "example.com", Port: "2222", Path: "/var/img/test.webp"},
		},
		{
			name: "ssh url without user or port",
			arg:  "ssh://robot/opt/data/scan.png",
			want: Target{Host: "robot", Path: "/opt/data/scan.png"},
		},
		{
			name: "ssh url tilde subpath",
			arg:  "ssh://robot/~/map.pgm",
			want: Target{Host: "robot", Path: "~/map.pgm"},
		},
		{
			name: "ssh url tilde root",
			arg:  "ssh://robot/~",
			want: Target{Host: "robot", Path: "~"},
		},
		{
			name: "ssh url percent-encoded spaces",
			arg:  "ssh://bob@srv/home/bob/my%20images/pic%201.png",
			want: Target{User: "bob", Host: "srv", Path: "/home/bob/my images/pic 1.png"},
		},
		{
			name: "ssh url ipv6 host",
			arg:  "ssh://user@[::1]:2200/tmp/a.png",
			want: Target{User: "user", Host: "::1", Port: "2200", Path: "/tmp/a.png"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok, err := ParseTarget(tc.arg)
			if err != nil {
				t.Fatalf("ParseTarget(%q) unexpected error: %v", tc.arg, err)
			}
			if !ok {
				t.Fatalf("ParseTarget(%q) ok = false, want true", tc.arg)
			}
			if got != tc.want {
				t.Errorf("ParseTarget(%q) = %+v, want %+v", tc.arg, got, tc.want)
			}
		})
	}
}

func TestParseTarget_LocalPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		arg  string
	}{
		{name: "empty", arg: ""},
		{name: "stdin dash", arg: "-"},
		{name: "simple local file", arg: "photo.png"},
		{name: "relative path", arg: "./dir/photo.png"},
		{name: "absolute path", arg: "/tmp/photo.png"},
		{name: "slash before colon", arg: "dir/sub:name.png"},
		{name: "backslash before colon", arg: `dir\sub:name.png`},
		{name: "windows drive backslash", arg: `C:\Users\me\img.png`},
		{name: "windows drive forward slash", arg: "d:/images/img.png"},
		{name: "leading colon empty host", arg: ":path.png"},
		{name: "trailing colon empty path", arg: "host:"},
		{name: "empty host after user", arg: "user@:/tmp/a.png"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok, err := ParseTarget(tc.arg)
			if err != nil {
				t.Fatalf("ParseTarget(%q) unexpected error: %v", tc.arg, err)
			}
			if ok {
				t.Errorf("ParseTarget(%q) ok = true (%+v), want false (local)", tc.arg, got)
			}
		})
	}
}

func TestParseTarget_LocalFilePriority(t *testing.T) {
	dir := t.TempDir()
	localColonFile := filepath.Join(dir, "host:img.png")
	if err := os.WriteFile(localColonFile, []byte("png"), 0o600); err != nil {
		t.Fatalf("failed to create local file: %v", err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	got, ok, err := ParseTarget("host:img.png")
	if err != nil {
		t.Fatalf("ParseTarget unexpected error: %v", err)
	}
	if ok {
		t.Errorf("expected local file precedence, got remote target %+v", got)
	}
}

func TestParseTarget_InvalidRemote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		arg  string
	}{
		{name: "ssh url empty host", arg: "ssh:///tmp/a.png"},
		{name: "ssh url empty path", arg: "ssh://robot"},
		{name: "ssh url root slash only", arg: "ssh://robot/"},
		{name: "ssh url port zero", arg: "ssh://robot:0/tmp/a.png"},
		{name: "ssh url port overflow", arg: "ssh://robot:65536/tmp/a.png"},
		{name: "ssh url non-numeric port", arg: "ssh://robot:abc/tmp/a.png"},
		{name: "ssh url host leading dash", arg: "ssh://-oProxyCommand=evil/tmp/a.png"},
		{name: "ssh url user leading dash", arg: "ssh://-evil@robot/tmp/a.png"},
		{name: "ssh url user whitespace", arg: "ssh://bad%20user@robot/tmp/a.png"},
		{name: "ssh url user control char", arg: "ssh://bad%0auser@robot/tmp/a.png"},
		{name: "scp host leading dash", arg: "-oProxyCommand=evil:/tmp/a.png"},
		{name: "scp user leading dash", arg: "-evil@robot:/tmp/a.png"},
		{name: "scp host whitespace", arg: "my host:/tmp/a.png"},
		{name: "scp user whitespace", arg: "bad user@robot:/tmp/a.png"},
		{name: "scp host control char", arg: "robot\n:/tmp/a.png"},
		{name: "scp empty user before at", arg: "@robot:/tmp/a.png"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, ok, err := ParseTarget(tc.arg)
			if err == nil {
				t.Errorf("ParseTarget(%q) expected error, got nil (ok=%v)", tc.arg, ok)
			}
		})
	}
}

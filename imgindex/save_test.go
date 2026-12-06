package imgindex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveFollowsOutputSymlink(t *testing.T) {
	dir := t.TempDir()
	realPath := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "index.json")
	if err := os.Symlink("real.json", link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	for _, root := range []string{"first", "second"} {
		if err := (&Index{Root: root}).Save(link); err != nil {
			t.Fatal(err)
		}
		saved, err := Load(realPath)
		if err != nil || saved.Root != root {
			t.Fatalf("target index = %+v, %v, want root %q", saved, err, root)
		}
		if target, err := os.Readlink(link); err != nil || target != "real.json" {
			t.Fatalf("output link = %q, %v", target, err)
		}
	}
}

package deltacache

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifiedCacheReplacement(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("HOME", root)
	path, err := Path("publisher", "../unsafe/id")
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"updater", "other"} {
		other, err := Path(scope, "../unsafe/id")
		if err != nil || other == path || strings.Contains(path, "unsafe") {
			t.Fatalf("scope/key collision: %v %v", other, err)
		}
	}
	src := filepath.Join(root, "full.zip")
	write := func(body string) string {
		if err := os.WriteFile(src, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	}
	first := write("first")
	if err := Save(path, src, first); err != nil {
		t.Fatal(err)
	}
	second := write("second")
	if Save(path, src, first) == nil || Verify(path, second) == nil || Verify(path, strings.ToUpper(first)) != nil {
		t.Fatal("bad replacement damaged the cached ZIP")
	}
	if err := Save(path, src, second); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 1 || Verify(path, second) != nil || Verify(path, first) == nil {
		t.Fatalf("expected a single replacement ZIP: %v %v", files, err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{path, filepath.Dir(path)} {
			info, err := os.Stat(name)
			if err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("cache permissions are too permissive for %s", name)
			}
		}
	}
}

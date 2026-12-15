package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectFilesSettings(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"XDG_CONFIG_HOME", "APPDATA", "HOME"} {
		t.Setenv(name, dir)
	}
	file, err := ConfigFilePath()
	if err != nil || !filepath.IsLocal(relativePath(t, dir, file)) {
		t.Fatalf("expected isolated settings: %q, %v", file, err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"allowNetwork":true}`, `{"allowNetwork":true,"projectFilesMode":"obsolete"}`} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		s, err := LoadSettings()
		if err != nil || s.ProjectFilesMode != ProjectFilesFast || !s.AllowNetwork || s.UprojectAssociated {
			t.Fatalf("unexpected migrated settings: %+v, %v", s, err)
		}
	}
	for _, mode := range []string{ProjectFilesFast, ProjectFilesMinimal, ProjectFilesFull} {
		s := DefaultSettings()
		s.ProjectFilesMode = mode
		if err := SaveSettings(s); err != nil {
			t.Fatal(err)
		}
		got, err := LoadSettings()
		if err != nil || got.ProjectFilesMode != mode {
			t.Fatalf("mode %q after reload: %+v, %v", mode, got, err)
		}
	}
}

func relativePath(t *testing.T, root, file string) string {
	t.Helper()
	rel, err := filepath.Rel(root, file)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

package main

import (
	"gorgeous-installer/internal/publishing"
	"os"
	"path/filepath"
	"testing"
)

func TestPublisherCannotUnlockThroughCLIProfile(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "unreachable.ps1")
	if err := os.WriteFile(script, []byte("throw 'must not run'"), 0600); err != nil {
		t.Fatal(err)
	}
	c := publishing.Default()
	c.SkipPlugin = true
	c.Platforms = []string{"Windows"}
	c.Items = []publishing.Item{{Kind: "demo", Name: "Flight", Path: script}}
	file := filepath.Join(root, "GorgeousPublish.json")
	if err := publishing.Save(file, c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", file)
	if runPublish(nil, func() bool { return false }) == 0 {
		t.Fatal("preflight ran without key")
	}
	if runPublish(nil, func() bool { return true }) != 0 {
		t.Fatal("authorized preflight failed")
	}
	calls := 0
	code := runPublish([]string{"--build", "--skip-plugin"}, func() bool { calls++; return calls == 1 })
	if code == 0 || calls != 2 {
		t.Fatal("disconnection not detected")
	}
	if _, err := os.Stat(filepath.Join(root, "Exports")); !os.IsNotExist(err) {
		t.Fatal("prepared an output after losing key")
	}
}

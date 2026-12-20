package main

import (
	"gorgeous-installer/internal/publishing"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPublishDiscoveryAndSSHPreflight(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile.json")
	c := publishing.Default()
	c.First = "5.4"
	c.Last = "5.4"
	c.Plugin = "Demo.uplugin"
	c.EngineRoot = ""
	c.Platforms = []string{"Mac"}
	if err := os.WriteFile(filepath.Join(dir, c.Plugin), []byte(`{"SupportedTargetPlatforms":["Mac"],"Modules":[{"Name":"Demo","Type":"Runtime"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishing.Save(profile, c); err != nil {
		t.Fatal(err)
	}
	run := func(flags ...string) int {
		return runPublish(append([]string{"--config", profile}, flags...), func() bool { return true })
	}
	if run("--list-platforms") != 0 || run("--list-platforms", "--build") == 0 {
		t.Fatal("discovery cannot build")
	}
	if run("--platforms", "Win64") == 0 {
		t.Fatal("CLI override bypassed the descriptor")
	}
	if run("--remote", "Mac=bad;host") == 0 {
		t.Fatal("CLI accepted an invalid hostname")
	}
	if _, err := exec.LookPath("ssh"); err == nil {
		if run("--remote", "Mac@5.4=build.invalid", "--remote-root", "Mac=/Users/Shared/Epic Games") != 0 {
			t.Fatal("SSH preflight unexpectedly requires local Unreal")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "Exports")); !os.IsNotExist(err) {
		t.Fatal("preflight produced output")
	}
	loaded, err := publishing.Load(profile)
	if err != nil || len(loaded.RemoteTargets) != 0 || len(loaded.RemoteEngineRoots) != 0 {
		t.Fatal("CLI overrides persisted")
	}
}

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

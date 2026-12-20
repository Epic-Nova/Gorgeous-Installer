//go:build cgo

package ui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publishing"
)

func prefillManifest(t *testing.T, path string, r publishing.Release) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func prefillFixture(t *testing.T) (string, publishing.Release, api.StoredRelease) {
	t.Helper()
	t.Setenv("GORGEOUS_OFFLINE", "1")
	dir := t.TempDir()
	manifest := filepath.Join(dir, "release.json")
	r := publishing.Release{Name: "Lab", Slug: "GorgeousLoadingScreens"}
	target := api.StoredRelease{Scope: "public-demo", Plugin: "GorgeousLoadingscreens", Kind: "content-example"}
	for _, name := range []string{"Lab.exe", "Manual.zip", "Other.exe"} {
		if err := os.MkdirAll(filepath.Join(dir, "Lab files"), 0700); err != nil {
			t.Fatal(err)
		}
		data := []byte("example")
		if name == "Manual.zip" {
			data = releaseZIPFixture(t, false)
		}
		for _, suffix := range []string{"", ".sha256"} {
			if suffix != "" {
				data = []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name))
			}
			rel := "Lab files/" + name + suffix
			if err := os.WriteFile(filepath.Join(dir, rel), data, 0600); err != nil {
				t.Fatal(err)
			}
			r.Artifacts = append(r.Artifacts, publishing.Artifact{Path: rel, Kind: "example", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
			if name != "Other.exe" {
				target.Artifacts = append(target.Artifacts, api.StoredArtifact{Name: name + suffix, Key: "public/examples/GorgeousLoadingscreens/" + name + suffix, Size: 9, SHA256: strings.Repeat("a", 64)})
			}
		}
	}
	prefillManifest(t, manifest, r)
	return manifest, r, target
}

func TestReleaseLocalFilesMatchesExactInventorySubset(t *testing.T) {
	manifest, _, target := prefillFixture(t)
	first := filepath.Join(filepath.Dir(manifest), "Lab files", "Lab.exe")
	second := filepath.Join(filepath.Dir(manifest), "Lab files", "Manual.zip")
	got := releaseLocalFiles(manifest, target)
	if got != first+"\n"+second {
		t.Fatalf("unexpected local files %q", got)
	}
	request := deliveryInput{mode: target.Kind, path: got, plugin: target.Plugin, version: "2"}
	plan, err := planReleaseFiles(request, true)
	if err != nil || len(plan.keys) != 4 {
		t.Fatalf("preview: %v", err)
	}
	for i, a := range target.Artifacts {
		if plan.keys[i] != a.Key {
			t.Fatalf("unexpected key %q", plan.keys[i])
		}
	}
	// A changed file of the same size is still a candidate for an update.
	// The full preview must catch the outdated sidecar.
	if err := os.WriteFile(first, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if releaseLocalFiles(manifest, target) != got {
		t.Fatal("prefill should only check metadata")
	}
	if _, err := planReleaseFiles(request, true); err == nil {
		t.Fatal("preview accepted a stale sidecar")
	}
}

func TestReleaseLocalFilesRejectsUntrustedOrIncompleteSelection(t *testing.T) {
	manifest, r, target := prefillFixture(t)
	for _, name := range []string{"", "release.json", "https://example.invalid/release.json", "//server/share/release.json", "\\\\server\\share\\release.json", filepath.Join(filepath.Dir(manifest), "custom.json")} {
		if releaseLocalFiles(name, target) != "" {
			t.Fatal("invalid source", name)
		}
	}
	for _, mutate := range []func(*api.StoredRelease){
		func(a *api.StoredRelease) { a.Scope = "system" },
		func(a *api.StoredRelease) { a.Plugin = "Other" },
		func(a *api.StoredRelease) { a.Kind = "demo" },
		func(a *api.StoredRelease) { a.PackID = "private" },
		func(a *api.StoredRelease) { a.Artifacts = a.Artifacts[1:] },
		func(a *api.StoredRelease) { a.Artifacts[0].Key = "public/demos/GorgeousLoadingscreens/Lab.exe" },
		func(a *api.StoredRelease) { a.Artifacts[0].Name = "Lab.exe\nManual.zip" },
		func(a *api.StoredRelease) { a.Artifacts = append(a.Artifacts, api.StoredArtifact{Name: "Missing.zip"}) },
	} {
		a := target
		a.Artifacts = slices.Clone(target.Artifacts)
		mutate(&a)
		if releaseLocalFiles(manifest, a) != "" {
			t.Fatalf("accepted invalid target %#v", a)
		}
	}
	for _, path := range []string{"../Lab.exe", "//host/dir/Lab.exe", "C:/dir/Lab.exe", "sub\nname/Lab.exe", "dir:stream/Lab.exe", "dir\\Lab.exe", "/Lab.exe", "other/Lab.exe"} {
		altered := r
		altered.Artifacts = slices.Clone(r.Artifacts)
		altered.Artifacts[0].Path = path
		prefillManifest(t, manifest, altered)
		if releaseLocalFiles(manifest, target) != "" {
			t.Fatal("unsafe or mismatched local name", path)
		}
	}
	for _, mutate := range []func(*publishing.Release){
		func(a *publishing.Release) { a.Slug = "Other" },
		func(a *publishing.Release) { a.Artifacts[1].Kind = "demo" },
		func(a *publishing.Release) { a.Artifacts[1].Path = "Lab.exe.sha256" },
		func(a *publishing.Release) { a.Artifacts[0].Size++ },
		func(a *publishing.Release) { a.Artifacts = a.Artifacts[:3] },
		func(a *publishing.Release) { a.Artifacts = append(a.Artifacts, a.Artifacts[0]) },
	} {
		altered := r
		altered.Artifacts = slices.Clone(r.Artifacts)
		mutate(&altered)
		prefillManifest(t, manifest, altered)
		if releaseLocalFiles(manifest, target) != "" {
			t.Fatal("accepted invalid local metadata")
		}
	}
}

func TestReleaseLocalFilesRejectsSymlink(t *testing.T) {
	manifest, r, target := prefillFixture(t)
	linked := filepath.Join(filepath.Dir(manifest), "linked")
	if err := os.Symlink(filepath.Join(filepath.Dir(manifest), "Lab files"), linked); err != nil {
		t.Skip("no symlink support", err)
	}
	for i := range r.Artifacts {
		r.Artifacts[i].Path = strings.Replace(r.Artifacts[i].Path, "Lab files/", "linked/", 1)
	}
	prefillManifest(t, manifest, r)
	if releaseLocalFiles(manifest, target) != "" {
		t.Fatal("accepted symlink in manifest path")
	}
}

package installer

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const stagedID = "12aabbcc11223344556677889900ffde"
const updateFixtureConfig = `{
	"packName":"CommonUIFoundation",
	"pluginName":"GorgeousCore",
	"packType":"hybrid",
	"availableVersions":[
		{"version":"5.4","path":"packs/CommonUIFoundation-5.4","shaFile":"packs/CommonUIFoundation-5.4.sha256"},
		{"version":"5.5","path":"packs/CommonUIFoundation-5.5","shaFile":"packs/CommonUIFoundation-5.5.sha256"},
		{"version":"Universal","path":"packs","supportedVersions":["5.4","5.5"]}
	]
}`

func writeUpdateArchive(t *testing.T, path string, members map[string]string) string {
	t.Helper()
	var body bytes.Buffer
	z := zip.NewWriter(&body)
	for name, payload := range members {
		entry, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(body.Bytes()))
}

func TestCheckedPublisherArchive(t *testing.T) {
	project := t.TempDir()
	archive := filepath.Join(project, "Saved", "Temp", "GorgeousUpdates", stagedID, "payload.zip")
	payload := map[string]string{
		"config.json": updateFixtureConfig,
		"packs/CommonUIFoundation-5.4/Content/Card.uasset":    "selected",
		"packs/CommonUIFoundation-5.4/Source/Module/Card.cpp": "code",
		"packs/CommonUIFoundation-5.5/Content/Card.uasset":    "wrong",
	}
	expected := writeUpdateArchive(t, archive, payload)
	plugin := filepath.Join(project, "Plugins", "GorgeousCore")
	t.Setenv("GORGEOUS_UPDATE_TARGET", "GorgeousCore")
	for _, bad := range []string{"short", strings.Repeat("x", 64), strings.Repeat("0", 64)} {
		err := ProcessZipUpdateWithChecksum(archive, project, 0, bad)
		if err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("invalid digest got %v", err)
		}
		if _, err := os.Stat(plugin); !os.IsNotExist(err) {
			t.Fatal("damaged archive wrote to project")
		}
		if _, err := os.Stat(archive); err != nil {
			t.Fatal("failed update removed helper ZIP")
		}
	}
	stage := t.TempDir()
	file, err := extractUpdateZip(archive, stage, strings.ToUpper(expected))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		plugin, ue string
		verified   bool
	}{
		{"GorgeousCore", "5.4", false},
		{"WrongPlugin", "5.4", true},
		{"GorgeousCore", "5.6", true},
	} {
		if _, err := updateManifest(stage, tc.plugin, tc.ue, tc.verified); err == nil {
			t.Fatalf("unexpectedly accepted %+v", tc)
		}
	}
	manifest, err := updateManifest(stage, "GorgeousCore", "5.4", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Instructions) != 2 {
		t.Fatalf("incorrect engine mapping %+v", manifest)
	}
	if err := applyUpdateFiles(stage, plugin, manifest); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"Content/Card.uasset": "selected", "Source/Module/Card.cpp": "code"} {
		value, err := os.ReadFile(filepath.Join(plugin, rel))
		if err != nil || string(value) != want {
			t.Fatalf("file %s: %s %v", rel, value, err)
		}
	}
	for _, excluded := range []string{"config.json", "packs"} {
		if _, err := os.Stat(filepath.Join(plugin, excluded)); !os.IsNotExist(err) {
			t.Fatalf("copied %s", excluded)
		}
	}
	cleanupUpdateArchive(filepath.Join(project, "Game.uproject"), archive, file)
	if _, err := os.Stat(filepath.Dir(archive)); !os.IsNotExist(err) {
		t.Fatalf("stage remained: %v", err)
	}
}

func TestCheckedUniversalPluginAndOfflineInstructions(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "zip.zip")
	conf := `{"packName":"GorgeousCore","pluginName":"GorgeousCore","packType":"hybrid","availableVersions":[{"version":"Universal","path":"packs/GorgeousCore-Universal"}]}`
	for _, tc := range []struct {
		path   string
		reject bool
	}{
		{"GorgeousCore.uplugin", false},
		{"Other.uplugin", true},
	} {
		sha := writeUpdateArchive(t, z, map[string]string{"config.json": conf, "packs/GorgeousCore-Universal/" + tc.path: "descriptor"})
		stage := t.TempDir()
		if _, err := extractUpdateZip(z, stage, sha); err != nil {
			t.Fatal(err)
		}
		m, err := updateManifest(stage, "GorgeousCore", "5.9", true)
		if (err != nil) != tc.reject || err == nil && len(m.Instructions) != 1 {
			t.Fatalf("unexpected descriptor %s: %v", tc.path, err)
		}
	}
	writeUpdateArchive(t, z, map[string]string{
		"UpdateInstructions.json": `{"PluginName":"GorgeousCore","Instructions":[{"Action":"UPDATE","Source":"body","Target":"Source/Test"}]}`,
		"body":                    "offline",
	})
	stage := t.TempDir()
	if err := extractZip(z, stage); err != nil {
		t.Fatal(err)
	}
	m, err := updateManifest(stage, "GorgeousCore", "5.4", false)
	if err != nil || len(m.Instructions) != 1 {
		t.Fatalf("offline instructions unavailable: %v", err)
	}
	if _, err := updateManifest(stage, "Wrong", "5.4", false); err == nil {
		t.Fatal("mismatched offline target accepted")
	}
}

func TestUpdateCleanupIsScopedToConsumedFile(t *testing.T) {
	for _, name := range []string{"wrong-id", "sibling", "manual", "replaced", "other-project"} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			id := stagedID
			if name == "wrong-id" {
				id = "not-a-guid"
			}
			z := filepath.Join(project, "Saved", "Temp", "GorgeousUpdates", id, "payload.zip")
			if name == "manual" {
				z = filepath.Join(project, "Downloads", "payload.zip")
			}
			sha := writeUpdateArchive(t, z, map[string]string{"payload": "archive"})
			info, err := extractUpdateZip(z, t.TempDir(), sha)
			if err != nil {
				t.Fatal(err)
			}
			sibling := filepath.Join(filepath.Dir(z), "keep.txt")
			if err := os.WriteFile(sibling, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if name == "replaced" {
				if err := os.Rename(z, z+".old"); err != nil {
					t.Fatal(err)
				}
				writeUpdateArchive(t, z, map[string]string{"replacement": "new"})
			}
			if name == "other-project" {
				project = t.TempDir()
			}
			cleanupUpdateArchive(project, z, info)
			if _, err := os.Stat(z); os.IsNotExist(err) != (name == "sibling") {
				t.Fatalf("wrong archive cleanup: %v", err)
			}
			if _, err := os.Stat(sibling); err != nil {
				t.Fatalf("removed unrelated file: %v", err)
			}
		})
	}
}

package integrationpack

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel string, data []byte) string {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0644); err != nil {
		t.Fatal(err)
	}
	return file
}
func jsonBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fixture struct {
	project, marker, owner, core, feature, dep, shared string
	m                                                  Manifest
	system                                             Manifest
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{project: t.TempDir(), feature: "Source/StorySystemIntegrations/Public/Interaction", dep: systemPublic("Core", "Interaction"), shared: "Source/CoreEditor/Public/SharedTests/InteractionTest.h"}
	src := t.TempDir()
	srcOwner := filepath.Join(src, "Plugins", "Story")
	srcCore := filepath.Join(src, "Plugins", "Core")
	f.owner = filepath.Join(f.project, "Plugins", "Narrative", "Story")
	f.core = filepath.Join(f.project, "Plugins", "Core")
	for _, p := range []string{srcOwner, f.owner} {
		write(t, p, "Story.uplugin", []byte("{}"))
		write(t, p, "Source/StorySystemIntegrations/StorySystemIntegrations.Build.cs", []byte("module shell"))
	}
	for _, p := range []string{srcCore, f.core} {
		write(t, p, "Core.uplugin", []byte("{}"))
	}
	write(t, f.project, "Game.uproject", []byte(`{"EngineAssociation":"5.7"}`))
	f.m = Manifest{PackType: Kind, ID: "InteractionBridge", PluginName: "Story", Version: "1.0", Name: "Interaction bridge", Description: "Story events", ExtendsSystemIDs: []string{"Interaction"}, Requirements: []Requirement{{"Interaction", "Core", "1.1"}}, SupportedEngineVersions: []string{"5.7"}, PayloadPaths: []string{f.feature}}
	f.system = Manifest{ID: "Interaction", Version: "1.2", PayloadPaths: []string{f.dep, f.shared}}
	f.marker = write(t, srcOwner, f.feature+"/"+sourceManifest, jsonBytes(t, f.m))
	write(t, srcOwner, f.feature+"/Bridge.h", []byte("owned payload"))
	write(t, srcCore, f.dep+"/"+sourceManifest, jsonBytes(t, f.system))
	write(t, srcCore, f.dep+"/Core.h", []byte("dependency"))
	write(t, srcCore, f.shared, []byte("test actor"))
	return f
}

func TestOfflineIntegrationLifecycle(t *testing.T) {
	f := newFixture(t)
	archive, err := Build(f.marker, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range z.File {
		if strings.Contains(entry.Name, ".Build.cs") || strings.HasSuffix(entry.Name, ".uplugin") {
			t.Fatalf("permanent module file included: %s", entry.Name)
		}
	}
	z.Close()
	for _, action := range []string{"install", "check", "remove", "remove", "reinstall", "check"} {
		if err := Run(archive, f.project, "Story", action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		_, err := os.Stat(filepath.Join(f.owner, f.feature, "Bridge.h"))
		if (action == "remove") != errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s unexpected feature state %v", action, err)
		}
		for _, file := range []string{filepath.Join(f.core, f.dep, "Core.h"), filepath.Join(f.core, f.shared), filepath.Join(f.owner, "Source/StorySystemIntegrations/StorySystemIntegrations.Build.cs")} {
			if _, err := os.Stat(file); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(t, f.owner, f.feature+"/Local.txt", []byte("keep"))
	if err := Run(archive, f.project, "Story", "remove"); err == nil {
		t.Fatal("untracked file was not preserved")
	}
	if _, err := os.Stat(filepath.Join(f.owner, f.feature, "Bridge.h")); err != nil {
		t.Fatal("failed removal changed source")
	}
}

func TestPreflightAndDependencyVersions(t *testing.T) {
	f := newFixture(t)
	archive, err := Build(f.marker, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"Other", "Story"} {
		if err := Run(archive, f.project, owner, "install"); err == nil {
			t.Fatalf("installed without prerequisites as %s", owner)
		}
	}
	write(t, f.core, f.dep+"/"+sourceManifest, jsonBytes(t, f.system))
	if err := Run(archive, f.project, "Story", "install"); err == nil {
		t.Fatal("lone regenerated system marker counted as installed")
	}
	write(t, f.core, f.dep+"/Core.h", []byte("valid dependency"))
	write(t, f.core, f.shared, []byte("actor"))
	old := f.system
	old.Version = "1.0"
	write(t, f.core, f.dep+"/"+sourceManifest, jsonBytes(t, old))
	if err := Run(archive, f.project, "Story", "install"); err == nil || !strings.Contains(err.Error(), "incompatible") {
		t.Fatalf("below minimum: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.owner, f.feature)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight changed project: %v", err)
	}
	write(t, f.core, f.dep+"/"+sourceManifest, jsonBytes(t, f.system))
	if err := Run(archive, f.project, "Story", "install"); err != nil {
		t.Fatal(err)
	}
	write(t, f.project, "Game.uproject", []byte(`{"EngineAssociation":"5.6"}`))
	if err := Run(archive, f.project, "Story", "reinstall"); err == nil {
		t.Fatal("unsupported engine accepted")
	}
}

func TestRejectModuleShellAndSelfRequirement(t *testing.T) {
	f := newFixture(t)
	m := f.m
	m.PayloadPaths = []string{"Source/StorySystemIntegrations"}
	if err := m.validate("Story", true); err == nil {
		t.Fatal("accepted ownership of permanent module")
	}
	m = f.m
	m.Requirements = []Requirement{{m.ID, "Story", ""}}
	if err := m.validate("Story", true); err == nil {
		t.Fatal("accepted self-dependency")
	}
}

func TestRollbackRestoresEarlierTargets(t *testing.T) {
	root := t.TempDir()
	old := write(t, root, "existing.h", []byte("original"))
	jobs := []replacement{
		{target: old, staged: write(t, root, "new.h", []byte("new")), backup: filepath.Join(root, "old.h")},
		{target: filepath.Join(root, "new-folder", "extra.h"), staged: write(t, root, "extra.h", []byte("extra")), backup: filepath.Join(root, "unused")},
		{target: filepath.Join(root, "failed.h"), staged: filepath.Join(root, "missing-staged-file"), backup: filepath.Join(root, "unused2")},
	}
	if err := commit(jobs); err == nil {
		t.Fatal("expected a late swap failure")
	}
	if err := restore(jobs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(old)
	if err != nil || string(data) != "original" {
		t.Fatalf("earlier file not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new-folder")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("new directory survived rollback: %v", err)
	}
}

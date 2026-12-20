package publishing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestProfileMatrixAndJobs(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "GorgeousPublish.json")
	c := Default()
	c.EngineRoot = "Engines"
	c.Plugin = "Sample/Sample.uplugin"
	c.Items = []Item{{Name: "Flight", Kind: "demo", Engine: "5.4", Path: "Examples/Flight.uproject"}, {Name: "Manual", Kind: "example", Path: "Build.ps1", Platforms: []string{"Windows"}}}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", path)
	cfg, err := Load(Discover())
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, jobs, err := resolve(path, cfg)
	if err != nil || len(jobs) != 13 || jobs[0].version != "5.0" || jobs[9].version != "5.9" || jobs[11].platform != "Linux" || jobs[12].item.Name != "Manual" {
		t.Fatalf("jobs %+v / %v", jobs, err)
	}
	if resolved.Plugin != filepath.Join(base, "Sample", "Sample.uplugin") || cfg.Items[0].Path != c.Items[0].Path {
		t.Fatal("relative paths changed")
	}
	if _, err = Plan(path, cfg); err == nil {
		t.Fatal("missing files not reported")
	}
	for _, bad := range []string{"5", "4.9", "5.10.0", "5.-1", "5.01"} {
		cfg.First = bad
		if _, _, _, err = resolve(path, cfg); err == nil {
			t.Errorf("accepted version %q", bad)
		}
	}
	putFixture(t, path, `{"password":"not-a-profile-field"}`)
	if _, err = Load(path); err == nil {
		t.Error("profile accepted a secret field")
	}
}
func TestPasswordAndReleaseInventory(t *testing.T) {
	root := t.TempDir()
	c := Default()
	c.First = "5.4"
	c.Last = c.First
	c.EngineRoot = root
	c.Platforms = []string{"Windows"}
	c.Plugin = filepath.Join(root, "Input", "Plugin.uplugin")
	c.Output = filepath.Join(root, "Output")
	putFixture(t, uat(engineDir(c, c.First)), "fixture")
	putFixture(t, c.Plugin, `{"VersionName":"Test-1.0-badbadb","Version":2}`)
	if err := Run(context.Background(), filepath.Join(root, "test.json"), c, "", nil); err == nil || !strings.Contains(err.Error(), "password") {
		t.Fatalf("missing password was not refused: %v", err)
	}
	for _, hash := range []string{"deadc0d", "feed123"} {
		if err := stamp(c.Plugin, hash); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(c.Plugin)
	if err != nil || !strings.Contains(string(data), "Test-1.0-feed123") {
		t.Fatalf("hash not refreshed: %s (%v)", data, err)
	}
	zipName := filepath.Join(c.Output, "Proof.zip")
	r := Release{Slug: "Sample", Name: "Sample"}
	if err = makeArchive(context.Background(), filepath.Dir(c.Plugin), "Sample", zipName, ""); err != nil {
		t.Fatal(err)
	}
	if err = r.record(c.Output, zipName, "plugin"); err == nil {
		t.Fatal("public plugin cannot be plaintext")
	}
	if err = makeArchive(context.Background(), filepath.Dir(c.Plugin), "Sample", zipName, "test-only"); err != nil {
		t.Fatal(err)
	}
	if err = r.record(c.Output, zipName, "plugin"); err != nil {
		t.Fatal(err)
	}
	if err = r.save(c.Output); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(c.Output, "release.json")
	got, err := LoadRelease(manifest)
	if err != nil || len(got.Artifacts) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	putFixture(t, zipName+".sha256", "changed")
	if _, err = LoadRelease(manifest); err == nil {
		t.Fatal("modified sidecar accepted")
	}
	if _, err = inspect(c.Output, "../other.zip", "demo"); err == nil {
		t.Fatal("unsafe relative path accepted")
	}
}

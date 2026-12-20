//go:build cgo

package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"gorgeous-installer/internal/publishing"
)

func TestPrepareDashboardRequiresFreshReviewAndIsolatesCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GorgeousPublish.json")
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", path)
	c := publishing.Default()
	c.SkipPlugin = true
	c.Slug = "GorgeousLoadingscreens"
	c.Platforms = []string{"Windows"}
	c.First = "5.4"
	c.Last = "5.10"
	c.Items = []publishing.Item{
		{Name: "Lab", Kind: "example", Path: "build.ps1", Args: []string{"-OutputDir", "{output}", "with spaces"}},
		{Name: "Demo", Kind: "demo", Path: "game.uproject", Engine: "5.4", Disabled: true},
	}
	if err := publishing.Save(path, c); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build.ps1"), []byte("throw 'Preflight must never run me'"), 0600); err != nil {
		t.Fatal(err)
	}
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Build")
	defer win.Close()
	p := &preparePanel{win: win}
	win.SetContent(p.view())
	win.Resize(fyne.NewSize(920, 640))
	if !reflect.DeepEqual(p.config(), c) || p.profile.Text != path {
		t.Fatalf("profile mismatch: %+v", p.config())
	}
	if p.credentials.Visible() || !p.build.Disabled() {
		t.Fatal("new scripts must be inactive and no password is needed for example-only builds")
	}
	test.Tap(p.check)
	if p.build.Disabled() || !strings.Contains(p.log.Text, filepath.Join(dir, "build.ps1")) {
		t.Fatal(p.log.Text)
	}
	p.output.SetText("Other")
	if !p.build.Disabled() {
		t.Fatal("editing output must invalidate review")
	}
	p.export.SetChecked(true)
	if !p.password.Password || !p.confirm.Password || !p.credentials.Visible() {
		t.Fatal("unmasked or missing plugin password")
	}
	p.reviewed = true
	p.refreshBuild()
	if !p.build.Disabled() {
		t.Fatal("empty password accepted")
	}
	p.password.SetText("fixture")
	p.confirm.SetText("mismatch")
	if !p.build.Disabled() {
		t.Fatal("mismatched confirmation accepted")
	}
	p.confirm.SetText("fixture")
	if p.build.Disabled() {
		t.Fatal("valid confirmation was rejected")
	}
	p.load(path)
	if p.password.Text != "" || p.confirm.Text != "" || !p.build.Disabled() {
		t.Fatal("loaded profile retained a password or previous review")
	}
}

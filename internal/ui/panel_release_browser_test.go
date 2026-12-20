//go:build cgo

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"gorgeous-installer/internal/api"
	"slices"
	"strings"
	"testing"
)

func browserFixture() api.ReleaseInventory {
	const prefix = "public/plugins/GorgeousLoadingscreens/"
	const name = "GorgeousLoadingScreens_UE_5.7_Win64.zip"
	const lab = "public/examples/GorgeousLoadingscreens/LoadingScreensLab.zip"
	record := api.StoredRelease{Scope: "public-demo", Kind: "encrypted-plugin", Plugin: "GorgeousLoadingscreens", Version: "v2", Current: true, Artifacts: []api.StoredArtifact{
		{Name: name, Key: prefix + name, Size: 12345678, SHA256: strings.Repeat("a", 64)},
		{Name: name + ".sha256", Key: prefix + name + ".sha256", Size: 99, SHA256: strings.Repeat("b", 64)},
	}}
	earlier := record
	earlier.Current = false
	earlier.Version = "v1"
	return api.ReleaseInventory{Releases: []api.StoredRelease{earlier, record}, Objects: []api.PublicReleaseObject{
		{Key: lab + ".sha256", Size: 80}, {Key: lab, Size: 200, LastModified: "2026-10-12T10:01:00Z"},
		{Key: prefix + name, Size: 12345678}, {Key: prefix + name + ".sha256", Size: 99},
	}}
}

func TestReleaseBrowserPairsFilesWithoutDiscardingRegistrationHistory(t *testing.T) {
	in := browserFixture()
	rows := releaseEntries(in, nil)
	if len(rows) != 3 || rows[0].id() == rows[1].id() || rows[2].source != storageSource || len(rows[2].record.Artifacts) != 2 {
		t.Fatal("unexpected grouping")
	}
	for _, row := range rows {
		if row.companion.Key != row.file.Key+".sha256" {
			t.Fatal("sidecar mismatch")
		}
	}
	sortReleaseEntries(rows, "Largest")
	if !rows[0].record.Current || rows[0].file.Size < rows[2].file.Size || !rows[0].matches(registrySource, "Plugins", "5.7 win64 .sha256") {
		t.Fatal("filter or size sorting failed")
	}
	sortReleaseEntries(rows, "Latest")
	if rows[0].source != storageSource || rows[0].matches(registrySource, allTypes, "") || rows[0].matches(allReleases, "Demos", "") {
		t.Fatal("public listing filter")
	}
	b := releaseBrowser{inventory: in}
	b.replaceStream(api.ReleaseAction{Scope: "public-demo", Kind: "encrypted-plugin", Plugin: "GorgeousLoadingscreens"}, nil)
	if len(releaseEntries(b.inventory, nil)) != 2 {
		t.Fatal("removed registrations must leave the underlying public files visible")
	}
}

func browserOption(m *fyne.Menu, label string) *fyne.MenuItem {
	for _, i := range m.Items {
		if i.Label == label {
			return i
		}
	}
	return nil
}

func TestReleaseBrowserCommandsAndLock(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Release browser")
	defer win.Close()
	g := &GUIApp{win: win}
	p := g.buildPublisherPanel(win, func(string, ...any) {}, func() {})
	win.SetContent(p)
	win.Resize(fyne.NewSize(845, 530))
	tabs := prepareControls[*container.AppTabs](p)[0]
	tabs.SelectIndex(3)
	b := g.releaseBrowser
	b.systems = []api.SystemItem{{SystemId: "GorgeousInstaller-Bin", DisplayName: "Installer", Version: "v3", Versions: []api.SystemVersionItem{{Version: "v2", IsMasterUpdate: true}, {Version: "v3"}}}}
	b.inventory = browserFixture()
	b.loaded, b.serviceLoaded = true, true
	b.render()
	if len(b.rows) != 5 || b.selected == "" {
		t.Fatal("inventory not visible")
	}
	test.Tap(b.filters[registrySource])
	b.search.SetText("5.7 v1")
	if len(b.rows) != 1 {
		t.Fatal("registered search failed")
	}
	row := newBrowserRow()
	row.bind(b, 0)
	test.TapSecondary(row)
	if win.Canvas().Overlays().Top() == nil {
		t.Fatal("right click did not open actions")
	}
	win.Canvas().Overlays().Remove(win.Canvas().Overlays().Top())
	menu := b.menu(b.rows[0])
	for _, label := range []string{"Make current…", "Update release…", "Remove registration…", "Copy storage key", "Copy SHA-256"} {
		if browserOption(menu, label) == nil {
			t.Fatalf("missing action %s", label)
		}
	}
	browserOption(menu, "Update release…").Action()
	if tabs.SelectedIndex() != 1 || !g.registrationUpload.Checked || g.registrationFields.kind() != "encrypted-plugin" || g.registrationFields.version.Text != "v1" {
		t.Fatal("selected release was not handed to the review form")
	}
	tabs.SelectIndex(3)
	b.search.SetText("")
	test.Tap(b.filters[storageSource])
	if len(b.rows) != 1 || browserOption(b.menu(b.rows[0]), "Remove registration…") != nil {
		t.Fatal("S3 objects do not have a registration to remove")
	}
	b.inventory.Truncated = true
	if browserOption(b.menu(b.rows[0]), "Register files…") != nil {
		t.Fatal("partial result treated as unregistered")
	}
	b.inventory.Truncated = false
	test.Tap(b.filters[serviceSource])
	for _, r := range b.rows {
		if (browserOption(b.menu(r), "Edit details…") != nil) != (r.record.Version == "v3") {
			t.Fatal("historical version edits latest metadata")
		}
	}
	browserOption(b.menu(b.rows[0]), "Build update…").Action()
	updates := prepareControls[*container.AppTabs](tabs.Selected().Content)[0]
	split := prepareControls[*container.Split](updates.Selected().Content)[0]
	radios := prepareControls[*widget.RadioGroup](split.Leading)
	if updates.SelectedIndex() != 1 || !slices.ContainsFunc(radios, func(r *widget.RadioGroup) bool { return r.Selected == "Binary" }) {
		t.Fatal("wrong installer payload")
	}
	g.lockPublisher(win, true)
	if b.selected != "" || len(b.rows) != 0 || b.loaded || len(b.inventory.Releases) != 0 || len(b.systems) != 0 {
		t.Fatal("private release state survived publisher lock")
	}
}

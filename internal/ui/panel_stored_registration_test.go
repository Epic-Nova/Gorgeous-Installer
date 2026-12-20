//go:build cgo

package ui

import (
	"context"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"gorgeous-installer/internal/api"
)

func TestReleaseBrowserBatchFiltersAndLock(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Manage releases")
	defer win.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &releaseBrowser{app: &GUIApp{win: win, publisherContext: ctx}, win: win}
	win.SetContent(b.view())
	win.Resize(fyne.NewSize(845, 530))
	b.loaded = true
	b.inventory = browserFixture()
	b.inventory.Objects = append(b.inventory.Objects, api.PublicReleaseObject{Key: "public/demos/GorgeousLoadingscreens/Game.zip", Size: 789})
	b.render()
	if b.selectFiles.Visible() {
		t.Fatal("registration offered without inventory grant")
	}
	b.inventory.InventoryToken = strings.Repeat("c", 64)
	b.render()
	test.Tap(b.selectFiles)
	if len(b.rows) != 2 || b.refresh.Disabled() || !b.registerBatch.Disabled() || b.source != storageSource {
		t.Fatal("expected only unregistered rows")
	}
	if browserOption(b.menu(b.rows[0]), "Register from S3…") != nil {
		t.Fatal("competing registration in batch mode")
	}
	b.kind.SetSelected("Examples")
	test.Tap(b.selectAll)
	b.kind.SetSelected("Demos")
	if !strings.Contains(b.batchSummary.Text, "1 selected outside") {
		t.Fatal("lost hidden selection")
	}
	row := newBrowserRow()
	row.bind(b, 0)
	if row.check.Checked {
		t.Fatal("recycled row has incorrect selection")
	}
	test.Tap(row.check)
	b.search.SetText("no match")
	if !b.selectAll.Disabled() || b.registerBatch.Disabled() || len(b.markedRows()) != 2 {
		t.Fatal("filter discarded earlier selections")
	}
	b.search.SetText("")
	test.Tap(b.selectAll)
	if len(b.markedRows()) != 1 || b.markedRows()[0].record.Kind != "example" {
		t.Fatal("clear visible discarded hidden items")
	}
	b.kind.SetSelectedIndex(0)
	b.order.SetSelected("Largest")
	test.Tap(b.selectAll)
	files, err := storedSelections(b.markedRows(), "1.0", "content-example")
	if err != nil || len(files) != 3 || files[0].Kind != "demo" || files[0].Size != 789 || files[1].Kind != "content-example" || files[2].Kind != files[1].Kind || files[2].Key != files[1].Key+".sha256" || files[2].Size != 80 || files[2].Version != "1.0" {
		t.Fatalf("incorrect selection %v: %v", files, err)
	}
	test.Tap(b.registerBatch)
	if win.Canvas().Overlays().Top() == nil {
		t.Fatal("missing review form")
	}
	win.Canvas().Overlays().Remove(win.Canvas().Overlays().Top())
	fresh := b.inventory
	fresh.InventoryToken = strings.Repeat("b", 64)
	b.acceptInventory(fresh)
	if len(b.markedRows()) != 2 {
		t.Fatal("renewing an expired inventory lost unchanged selections")
	}
	fresh.Objects = slices.Clone(fresh.Objects)
	fresh.Objects[0].LastModified = "2026-12-10T10:01:00Z"
	b.acceptInventory(fresh)
	if len(b.markedRows()) != 1 || b.markedRows()[0].record.Kind != "demo" || b.warning == "" {
		t.Fatal("changed companion stayed selected after refresh")
	}
	b.inventory.Truncated = true
	b.render()
	if b.marked != nil || b.selectFiles.Visible() || b.batchBar.Visible() {
		t.Fatal("partial listing kept direct registration")
	}
	b.inventory.Truncated = false
	b.render()
	if browserOption(b.menu(b.rows[0]), "Register from S3…") == nil {
		t.Fatal("missing single registration")
	}
	test.Tap(b.selectFiles)
	test.Tap(b.selectAll)
	cancel()
	b.clear()
	if len(b.markedRows()) != 0 || b.marked != nil || b.inventory.InventoryToken != "" || b.batchBar.Visible() {
		t.Fatal("selection persisted after lock")
	}
}

func TestReleaseBrowserRegistrationBoundaries(t *testing.T) {
	b := &releaseBrowser{inventory: browserFixture()}
	rows := releaseEntries(b.inventory, nil)
	if _, err := storedSelections(rows, "v1", "example"); err == nil {
		t.Fatal("registered entry admitted")
	}
	if _, err := storedSelections(slices.Repeat(rows[2:], 33), "v1", "example"); err == nil {
		t.Fatal("ignored sidecars in batch size")
	}
	if selections, err := storedSelections(rows[2:], "v1", "example"); err != nil || len(selections) != 2 {
		t.Fatal("single registration missing companion")
	}
	update := b.inventory.Releases[1]
	update.Artifacts = append(slices.Clone(update.Artifacts), api.StoredArtifact{Name: "Sample.zip", Size: 100, Key: "public/plugins/GorgeousLoadingscreens/Sample.zip"})
	lab := rows[2].record
	lab.Version = "v1"
	b.mergeStored([]api.StoredRelease{update, lab})
	if len(b.inventory.Releases) != 3 || b.inventory.Releases[0].Version != "v1" || len(b.inventory.Releases[1].Artifacts) != 3 || !b.inventory.Releases[1].Current {
		t.Fatal("lost earlier version or current state")
	}
	for _, row := range releaseEntries(b.inventory, nil) {
		if row.source == storageSource {
			t.Fatal("registered object remained in S3 only")
		}
	}
}

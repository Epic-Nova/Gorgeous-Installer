//go:build cgo

package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
)

func (b *releaseBrowser) setupBatch() {
	b.selectFiles = widget.NewButtonWithIcon("Select files", theme.CheckButtonCheckedIcon(), func() {
		b.source = storageSource
		b.marked = map[string]bool{}
		b.render()
	})
	b.selectAll = widget.NewButton("Select visible", func() {
		clearVisible := b.allVisibleMarked()
		for _, row := range b.rows {
			if clearVisible {
				delete(b.marked, row.file.Key)
			} else {
				b.marked[row.file.Key] = true
			}
		}
		b.selectionCount()
		b.list.Refresh()
	})
	b.registerBatch = widget.NewButtonWithIcon("Register selected", theme.ConfirmIcon(), func() {
		b.registerStored(b.markedRows())
	})
	b.registerBatch.Importance = widget.HighImportance
	cancel := widget.NewButton("Cancel", func() {
		b.marked = nil
		b.render()
	})
	b.batchSummary = browserLine("", false)
	b.batchBar = container.NewBorder(nil, nil, b.selectAll, container.NewHBox(cancel, b.registerBatch), b.batchSummary)
}

// Keep the full selection across searches, including files outside the visible filter.
func (b *releaseBrowser) markedRows() []releaseEntryView {
	var rows []releaseEntryView
	for _, r := range releaseEntries(b.inventory, nil) {
		if r.source == storageSource && b.marked[r.file.Key] {
			rows = append(rows, r)
		}
	}
	sortReleaseEntries(rows, "Name")
	return rows
}

// A refreshed inventory grant can keep selections only while the same
// unregistered payload and checksum are still listed with identical metadata.
func (b *releaseBrowser) acceptInventory(next api.ReleaseInventory) {
	if len(b.marked) > 0 {
		old := map[string]api.PublicReleaseObject{}
		for _, object := range b.inventory.Objects {
			old[object.Key] = object
		}
		fresh := map[string]api.PublicReleaseObject{}
		for _, object := range next.Objects {
			fresh[object.Key] = object
		}
		kept := map[string]bool{}
		for _, row := range releaseEntries(next, nil) {
			key := row.file.Key
			side := key + ".sha256"
			if row.source == storageSource && b.marked[key] && old[key] == fresh[key] && old[side] == fresh[side] && row.companion.Key == fresh[side].Key {
				kept[key] = true
			}
		}
		if len(kept) != len(b.marked) {
			b.warning = "Selection changed · review files"
		}
		b.marked = kept
	}
	b.inventory = next
	b.loaded = true
}

func (b *releaseBrowser) allVisibleMarked() bool {
	return len(b.rows) > 0 && !slices.ContainsFunc(b.rows, func(r releaseEntryView) bool { return !b.marked[r.file.Key] })
}

func (b *releaseBrowser) batchControls(count int) {
	canSelect := b.loaded && b.inventory.InventoryToken != "" && !b.inventory.Truncated && !b.inventory.StorageUnavailable
	if !canSelect || b.source != storageSource {
		b.marked = nil
	}
	b.selectFiles.Hide()
	if b.marked != nil {
		b.batchBar.Show()
		b.selectionCount()
	} else {
		b.batchBar.Hide()
		if canSelect && count > 0 && !b.busy && (b.source == storageSource || b.source == allReleases) {
			b.selectFiles.Show()
		}
	}
}

func (b *releaseBrowser) selectionCount() {
	hidden := len(b.marked)
	for _, row := range b.rows {
		if b.marked[row.file.Key] {
			hidden--
		}
	}
	if hidden > 0 {
		b.batchSummary.SetText(fmt.Sprintf("%d selected outside this filter", hidden))
	} else {
		b.batchSummary.SetText("Matching .sha256 files are included")
	}
	if b.allVisibleMarked() {
		b.selectAll.SetText("Clear visible")
	} else {
		b.selectAll.SetText("Select visible")
	}
	if len(b.rows) == 0 || b.busy {
		b.selectAll.Disable()
	} else {
		b.selectAll.Enable()
	}
	b.registerBatch.SetText(fmt.Sprintf("Register selected (%d)", len(b.marked)))
	if len(b.marked) == 0 || b.busy {
		b.registerBatch.Disable()
	} else {
		b.registerBatch.Enable()
	}
	b.batchBar.Refresh()
}

func storedSelections(rows []releaseEntryView, version, exampleKind string) ([]api.StoredSelection, error) {
	var files []api.StoredSelection
	for _, row := range rows {
		if row.source != storageSource || row.record.Scope != "public-demo" {
			return nil, fmt.Errorf("choose unregistered public files from S3 only")
		}
		kind := row.record.Kind
		if kind == "example" {
			kind = exampleKind
		}
		for _, f := range []api.StoredArtifact{row.file, row.companion} {
			if f.Key != "" {
				files = append(files, api.StoredSelection{Key: f.Key, Size: f.Size, Kind: kind, Version: version})
			}
		}
	}
	if len(files) == 0 || len(files) > 64 {
		return nil, fmt.Errorf("selected %d objects including checksum files. Select between 1 and 64 per batch", len(files))
	}
	return files, nil
}

func (b *releaseBrowser) registerStored(rows []releaseEntryView) {
	session := b.app.publisherContext
	inventory := b.inventory
	if b.busy || session == nil || session.Err() != nil || inventory.InventoryToken == "" || inventory.Truncated || inventory.StorageUnavailable {
		return
	}
	files, err := storedSelections(rows, "", "example")
	if err != nil {
		dialog.ShowError(err, b.win)
		return
	}

	version := releaseEntry("", "e.g. GT-L-1.0")
	version.Validator = func(value string) error { return api.ValidateStoredVersion(strings.TrimSpace(value)) }
	info := fmt.Sprintf("%d selected  ·  %d matching checksums", len(rows), len(files)-len(rows))
	fields := []*widget.FormItem{
		widget.NewFormItem("Files", releaseText(info)),
		widget.NewFormItem("Version", version),
	}
	kinds := []string{"example", "content-example", "project-example", "game-feature-example"}
	var labels []string
	for _, kind := range kinds {
		labels = append(labels, releaseKindLabel(kind))
	}
	examples := widget.NewSelect(labels, nil)
	examples.SetSelectedIndex(0)
	if slices.ContainsFunc(rows, func(r releaseEntryView) bool { return r.record.Kind == "example" }) {
		fields = append(fields, widget.NewFormItem("Example type", examples))
	}
	fields = append(fields, widget.NewFormItem("Review", releaseText("Check the selected files against S3 before signing. No file will be uploaded or replaced.")))
	d := dialog.NewForm("Register from S3", "Review files", "Cancel", fields, func(ok bool) {
		if !ok || session.Err() != nil {
			return
		}
		selected, err := storedSelections(rows, strings.TrimSpace(version.Text), kinds[examples.SelectedIndex()])
		if err != nil {
			dialog.ShowError(err, b.win)
			return
		}
		b.request("Verifying S3 files…", func(ctx context.Context, _ func(string) (string, error)) (func(), error) {
			review, err := api.ReviewStored(ctx, inventory, selected)
			return func() { b.confirmStored(session, review, selected) }, err
		})
	}, b.win)
	d.Resize(fyne.NewSize(525, 330))
	showSystemDialog(session, d)
	b.win.Canvas().Focus(version)
}

func (b *releaseBrowser) confirmStored(session context.Context, review *api.StoredReview, selected []api.StoredSelection) {
	files := review.Artifacts()
	if len(files) == 0 || len(files) != len(selected) || session.Err() != nil {
		return
	}
	list := container.NewVBox()
	for i, f := range files {
		item := selected[i]
		key := releaseText(f.Key)
		key.Wrapping = fyne.TextWrapBreak
		key.TextStyle = fyne.TextStyle{Bold: true}
		digest := releaseText(f.SHA256)
		digest.SizeName = theme.SizeNameCaptionText
		digest.TextStyle = fyne.TextStyle{Monospace: true}
		digest.Wrapping = fyne.TextWrapBreak
		list.Add(container.NewVBox(key, newGTLabel(fmt.Sprintf("%s  ·  %d B  ·  SHA-256", releaseKindLabel(item.Kind), f.Size)), digest, widget.NewSeparator()))
	}
	version := selected[0].Version
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	title := releaseText(fmt.Sprintf("%d verified objects  ·  %s", len(files), version))
	title.Wrapping = fyne.TextWrapBreak
	title.TextStyle = fyne.TextStyle{Bold: true}
	body := container.NewBorder(container.NewVBox(title, widget.NewSeparator()), releaseText("One YubiKey signature registers this selection. Current versions stay unchanged."), nil, nil, container.NewVScroll(list))
	d := dialog.NewCustomConfirm("Review S3 registration", "Sign and register", "Cancel", body, func(ok bool) {
		if !ok || session.Err() != nil {
			return
		}
		b.signed(func(ctx context.Context, sign func(string) (string, error)) (func(), error) {
			updates, err := review.Register(ctx, sign)
			return func() {
				b.mergeStored(updates)
				b.marked = nil
				b.source = registrySource
				for _, entry := range releaseEntries(api.ReleaseInventory{Releases: updates}, nil) {
					if entry.file.Key == files[0].Key || entry.companion.Key == files[0].Key {
						b.selected = entry.id()
						break
					}
				}
				b.kind.SetSelectedIndex(0)
				b.search.SetText("")
				b.log("Registered %d S3 objects in %d releases.", len(files), len(updates))
			}, err
		})
	}, b.win)
	size := b.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(680, size.Width-40), min(530, size.Height-40)))
	showSystemDialog(session, d)
}

// Stored registration returns the touched versions, not the complete history.
func (b *releaseBrowser) mergeStored(updates []api.StoredRelease) {
	for _, u := range updates {
		b.inventory.Releases = slices.DeleteFunc(b.inventory.Releases, func(r api.StoredRelease) bool {
			return r.Scope == u.Scope && r.Plugin == u.Plugin && r.Kind == u.Kind && r.PackID == u.PackID && r.Version == u.Version
		})
		b.inventory.Releases = append(b.inventory.Releases, u)
	}
}

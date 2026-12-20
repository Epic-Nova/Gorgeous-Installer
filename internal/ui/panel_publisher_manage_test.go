//go:build cgo

package ui

import (
	"context"
	"reflect"
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
)

func TestSystemEditFormOnlyPatchesVisibleChanges(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	for _, s := range []api.SystemItem{
		{SystemId: "GorgeousInstaller-Bin", Version: "v1", TargetPluginName: "Existing", SourcePaths: []string{"A"}, MinimumCoreVersion: "1.0", IsCoreSystem: true},
		{SystemId: "Plugin", Version: "v1", TargetPluginName: "Plugin", MinimumCoreVersion: "1.0"},
		{SystemId: "Pack", Version: "v1", MetadataVersion: "v2", TargetPluginName: "Existing", IsCoreSystem: true, SourcePaths: []string{" A ", "B"}, ContentPaths: []string{"C"}, MinimumCoreVersion: "1.0"},
	} {
		t.Run(s.SystemId, func(t *testing.T) {
			s.DisplayName, s.Description = "Original", "First\nSecond"
			items, changes := systemEditForm(s)
			entries := map[string]*widget.Entry{}
			var core *widget.Check
			for _, item := range items {
				switch e := item.Widget.(type) {
				case *widget.Entry:
					entries[item.Text] = e
				case *widget.Check:
					core = e
				}
			}
			if !changes().Empty() {
				t.Fatalf("opening the form generated a patch %+v", changes())
			}
			if (core != nil) != s.IsPackUpdate() || (entries["Target plugin"] != nil) != s.IsPluginUpdate() || (entries["Minimum Core version"] == nil) != s.IsInstallerUpdate() {
				t.Fatal("wrong controls for type")
			}
			display := entries["Display name"]
			display.SetText(" ")
			if display.Validate() == nil {
				t.Error("allowed clearing the display name")
			}
			name := "Renamed"
			display.SetText(name)
			version := "v1"
			if s.IsPackUpdate() {
				version = "v2"
			}
			if want := (api.SystemMetadataPatch{MetadataVersion: version, DisplayName: &name}); !reflect.DeepEqual(changes(), want) {
				t.Fatalf("renaming changed unrelated fields %+v", changes())
			}
			display.SetText(s.DisplayName)
			entries["Description"].SetText("")
			empty := ""
			want := api.SystemMetadataPatch{MetadataVersion: version, Description: &empty}
			if core != nil {
				if !core.Checked || entries["Source paths"].Text != " A \nB" {
					t.Fatal("pack values missing")
				}
				entries["Source paths"].SetText(" \n")
				entries["Content paths"].SetText("\n C\r\n")
				entries["Minimum Core version"].SetText("")
				core.SetChecked(false)
				no := false
				want.SourcePaths, want.MinimumCoreVersion, want.IsCoreSystem = []string{}, &empty, &no
			}
			if target := entries["Target plugin"]; target != nil {
				target.SetText("")
				if target.Validate() == nil {
					t.Fatal("allowed clearing the target plugin")
				}
				plugin := "NewTarget"
				target.SetText(plugin)
				want.TargetPluginName = &plugin
			}
			if !reflect.DeepEqual(changes(), want) {
				t.Fatalf("got %+v, want %+v", changes(), want)
			}
		})
	}
}

func TestSystemDialogsRequireOriginalPublisherSession(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Release details")
	defer win.Close()
	s := api.SystemItem{SystemId: "Plugin", Version: "v1", DisplayName: "Demo", TargetPluginName: "Demo"}
	g := &GUIApp{}
	g.releaseBrowser = &releaseBrowser{app: g, win: win}
	log := func(string, ...any) {}
	stack := win.Canvas().Overlays()
	g.showEditDialog(s, win, nil, log)
	g.showDeleteDialog(s, win, nil, log)
	if stack.Top() != nil {
		t.Fatal("opened a privileged dialog while locked")
	}

	g.unlockPublisher()
	session := g.publisherContext
	g.showEditDialog(s, win, nil, log)
	if stack.Top() == nil {
		t.Fatal("missing edit dialog")
	}
	button := func(text string) *widget.Button {
		t.Helper()
		for _, b := range prepareControls[*widget.Button](stack.Top()) {
			if b.Text == text {
				return b
			}
		}
		t.Fatalf("missing action %s", text)
		return nil
	}
	button("Save changes").OnTapped()
	if stack.Top() != nil || g.releaseBrowser.busy {
		t.Fatal("no-op edit requested a signature")
	}
	g.showDeleteDialog(s, win, nil, log)
	button("Delete version…").OnTapped()
	confirm := button("Delete version").OnTapped
	button("Cancel").OnTapped()
	g.revokePublisher()
	g.unlockPublisher()
	defer g.revokePublisher()
	confirm()
	g.changeSystem(session, s.SystemId, "Save", func(context.Context, string) error {
		t.Error("revived stale edit")
		return nil
	}, nil, log)
	if g.releaseBrowser.busy || stack.Top() != nil {
		t.Fatal("relocking revived a stale dialog")
	}
}

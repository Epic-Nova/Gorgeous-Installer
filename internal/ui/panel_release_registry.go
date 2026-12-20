//go:build cgo

package ui

import (
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
)

const (
	deliveryInventory   = "Prepared release"
	deliveryPublic      = "demo"
	deliverySystem      = "system"
	deliveryIntegration = "integration-pack"
)

// All three operations use the same release vocabulary as the CLI. Keep
// display names here instead of duplicating routing or storage-key logic.
func releaseKindLabel(kind string) string {
	names := map[string]string{
		"demo": "Demo", "example": "Example", "encrypted-plugin": "Encrypted plugin",
		"content-example": "Content example", "project-example": "Project example", "game-feature-example": "Game Feature example",
		"system": "System", "content": "Content pack", "code": "Code pack", "hybrid": "Hybrid pack",
		"plugin-update": "Plugin update", "installer-source": "Installer source", "installer-binary": "Installer binary",
		"integration-pack": "Integration pack",
	}
	if name, ok := names[kind]; ok {
		return name
	}
	return kind
}

type releaseFields struct {
	mode                           *widget.Select
	kinds                          []string
	plugin, version, pack          *widget.Entry
	pluginRow, versionRow, packRow *fyne.Container
	list, register                 bool
	defaultSlug                    string
	resetSource                    func()
}

func newReleaseFields(operation string) *releaseFields {
	f := &releaseFields{list: operation == "list", register: operation == "register"}
	if operation == "deliver" {
		f.kinds = append(f.kinds, deliveryInventory)
	}
	for _, scope := range []string{"public-demo", "system", "integration-pack"} {
		f.kinds = append(f.kinds, api.ReleaseKinds(scope)...)
	}
	var labels []string
	for _, kind := range f.kinds {
		labels = append(labels, releaseKindLabel(kind))
	}
	f.mode = widget.NewSelect(labels, nil)
	f.plugin = releaseEntry("", "e.g. GorgeousCore")
	f.version = releaseEntry("", "e.g. GT-C-1-Beta-1-General")
	f.pack = releaseEntry("", "Integration pack ID")
	f.pluginRow = container.NewVBox(newGTLabel("Plugin"), f.plugin)
	f.versionRow = container.NewVBox(newGTLabel("Release version"), f.version)
	f.packRow = container.NewVBox(newGTLabel("Pack ID"), f.pack)
	return f
}

func (f *releaseFields) kind() string {
	if i := f.mode.SelectedIndex(); i >= 0 && i < len(f.kinds) {
		return f.kinds[i]
	}
	return ""
}

func (f *releaseFields) bind(changed func()) {
	for _, field := range []*widget.Entry{f.plugin, f.version, f.pack} {
		field.OnChanged = func(string) { changed() }
	}
	f.mode.OnChanged = func(string) {
		kind := f.kind()
		f.pack.SetText("")
		f.version.SetText("")
		if f.resetSource != nil {
			f.resetSource()
		}
		switch kind {
		case "installer-source":
			f.plugin.Disable()
			f.plugin.SetText("GorgeousInstaller-Source")
		case "installer-binary":
			f.plugin.Disable()
			f.plugin.SetText("GorgeousInstaller-Bin")
		default:
			f.plugin.Enable()
			if api.ReleaseScope(kind) == "public-demo" || kind == deliveryInventory {
				f.plugin.SetText(f.defaultSlug)
			} else {
				f.plugin.SetText("")
			}
		}
		f.pluginRow.Show()
		f.versionRow.Hide()
		f.packRow.Hide()
		if kind == deliveryInventory {
			f.pluginRow.Hide()
		} else {
			if !f.list && (f.register || api.ReleaseScope(kind) != "public-demo") {
				f.versionRow.Show()
			}
			if kind == deliveryIntegration {
				f.packRow.Show()
			}
		}
		changed()
	}
	f.mode.SetSelectedIndex(0)
}

func (f *releaseFields) request(path string) deliveryInput {
	r := deliveryInput{mode: f.kind(), plugin: strings.TrimSpace(f.plugin.Text), path: path}
	if f.versionRow.Visible() {
		r.version = strings.TrimSpace(f.version.Text)
	}
	if f.packRow.Visible() {
		r.pack = strings.TrimSpace(f.pack.Text)
	}
	return r
}

func (r deliveryInput) action(name string) api.ReleaseAction {
	return api.ReleaseAction{Action: name, Kind: r.mode, Scope: api.ReleaseScope(r.mode), Plugin: r.plugin, PackID: r.pack, Version: r.version}
}

func targetCaption(in api.ReleaseAction) string {
	parts := []string{releaseKindLabel(in.Kind), in.Plugin}
	for _, s := range []string{in.PackID, in.Version} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "  ·  ")
}

func (f *releaseFields) selectTarget(target api.StoredRelease) {
	if i := slices.Index(f.kinds, target.Kind); i >= 0 {
		f.mode.SetSelectedIndex(i)
		f.plugin.SetText(target.Plugin)
		f.version.SetText(target.Version)
		f.pack.SetText(target.PackID)
	}
}

func (g *GUIApp) linkPreparedProfile(path, slug string) {
	g.deliveryProfile.SetText(path)
	g.registrationProfile.SetText(path)
	g.releaseBrowser.profileSlug = slug
	for _, fields := range []*releaseFields{g.deliveryFields, g.registrationFields} {
		fields.defaultSlug = slug
		if fields.kind() == deliveryInventory || api.ReleaseScope(fields.kind()) == "public-demo" {
			fields.plugin.SetText(slug)
		}
	}
}

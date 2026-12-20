//go:build cgo

package ui

import (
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

func (g *GUIApp) buildRegistryPanel(win fyne.Window, appendStatus func(string, ...any), edit func(api.StoredRelease)) fyne.CanvasObject {
	fields := newReleaseFields("list")
	status := newGTValueLabel("Choose a release type")
	welcome := releaseText("Load versions to inspect the registered files, choose a current version or remove a registration. Stored downloads are kept when a registration is removed.")
	results := container.NewVBox(welcome)
	scroll := container.NewVScroll(results)
	load := widget.NewButtonWithIcon("Load versions", theme.ViewRefreshIcon(), nil)
	load.Importance = widget.HighImportance
	form := container.NewVBox(fields.mode, fields.pluginRow, fields.packRow, releaseText("A YubiKey signature is required to read or change the release list."))
	left := releaseSection("Release type", container.NewBorder(nil, load, nil, nil, container.NewVScroll(form)))
	right := releaseSection("Registered versions", container.NewBorder(container.NewPadded(status), nil, nil, nil, scroll))
	columns := container.NewHSplit(left, right)
	columns.Offset = .41
	surface := publisherSurface(container.NewPadded(columns))
	busy := false
	revision := 0
	fields.bind(func() {
		revision++
		if api.ValidateReleaseAction(fields.request("").action("list")) == nil {
			setCanvasText(status, "Ready to load")
		} else {
			setCanvasText(status, "Complete the release details")
		}
		results.Objects = []fyne.CanvasObject{welcome}
		form.Refresh()
		results.Refresh()
		surface.Refresh()
	})
	var execute func(api.ReleaseAction)
	render := func(records []api.StoredRelease) {
		results.RemoveAll()
		setCanvasText(status, fmt.Sprintf("Versions  ·  %d", len(records)))
		if len(records) == 0 {
			results.Add(releaseText("No versions have been registered for this target."))
		}
		for _, record := range records {
			title := record.Version
			if record.Current {
				title += "  ·  current"
			}
			var details []string
			for _, f := range record.Artifacts {
				details = append(details, fmt.Sprintf("%s\n%d bytes  ·  SHA-256\n%s", f.Key, f.Size, f.SHA256))
			}
			paths := releaseText(strings.Join(details, "\n\n"))
			paths.Wrapping = fyne.TextWrapBreak
			paths.SizeName = theme.SizeNameCaptionText
			files := widget.NewAccordion(widget.NewAccordionItem(fmt.Sprintf("Files (%d)", len(details)), paths))
			confirm := func(operation string) {
				if busy {
					return
				}
				target := api.ReleaseAction{Action: operation, Scope: record.Scope, Kind: record.Kind, Plugin: record.Plugin, Version: record.Version, PackID: record.PackID}
				question, body := "Make this version current?", targetCaption(target)
				if operation == "delete" {
					question = "Remove this registration?"
					body += "\n\nStored files will be kept."
				}
				rev := revision
				dialog.ShowConfirm(question, body, func(ok bool) {
					if ok && rev == revision {
						execute(target)
					}
				}, win)
			}
			current := widget.NewButton("Make current", func() { confirm("promote") })
			if record.Current {
				current.Disable()
			}
			update := widget.NewButtonWithIcon("Update", theme.DocumentCreateIcon(), func() {
				if !busy {
					edit(record)
				}
			})
			remove := widget.NewButtonWithIcon("Remove", theme.DeleteIcon(), func() { confirm("delete") })
			remove.Importance = widget.DangerImportance
			buttons := container.NewGridWithColumns(3, update, current, remove)
			results.Add(newGTRoundedSurface(gtBg0, 8, container.NewPadded(container.NewVBox(newGTValueLabel(title), files, buttons))))
		}
		results.Refresh()
		surface.Refresh()
		scroll.ScrollToTop()
	}
	execute = func(action api.ReleaseAction) {
		if busy {
			return
		}
		if err := api.ValidateReleaseAction(action); err != nil {
			dialog.ShowError(err, win)
			return
		}
		busy = true
		rev := revision
		load.Disable()
		setCanvasText(status, "Requesting signed access…")
		ctx := g.publisherContext
		if ctx == nil || ctx.Err() != nil {
			busy = false
			load.Enable()
			setCanvasText(status, "Publisher access required")
			return
		}
		go func() {
			records, err := api.ManageRelease(ctx, action, func(challenge string) (string, error) {
				return g.performPIVSign(win, challenge, appendStatus, nil)
			})
			fyne.Do(func() {
				busy = false
				load.Enable()
				if ctx.Err() != nil {
					setCanvasText(status, "Request cancelled")
					return
				}
				if rev != revision {
					return
				}
				if err != nil {
					setCanvasText(status, "Could not complete the request")
					dialog.ShowError(err, win)
					return
				}
				render(records)
			})
		}()
	}
	load.OnTapped = func() { execute(fields.request("").action("list")) }
	g.registryFields = fields
	return surface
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
	for _, fields := range []*releaseFields{g.deliveryFields, g.registrationFields, g.registryFields} {
		fields.defaultSlug = slug
		if fields.kind() == deliveryInventory || api.ReleaseScope(fields.kind()) == "public-demo" {
			fields.plugin.SetText(slug)
		}
	}
}

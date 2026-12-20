//go:build cgo

package ui

import (
	"context"
	"errors"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
)

// The menu, its confirmation, and the signed action share one unlock. A new
// session must never revive an old confirmation after a YubiKey was removed.
func showSystemDialog(ctx context.Context, d dialog.Dialog) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { fyne.Do(d.Hide) })
	d.SetOnClosed(func() { stop() })
	d.Show()
}

func (g *GUIApp) showDeleteDialog(s api.SystemItem, win fyne.Window, refreshList func(), appendStatus func(string, ...any)) {
	ctx := g.publisherContext
	if ctx == nil || ctx.Err() != nil {
		return
	}
	var d dialog.Dialog
	confirm := func(label, message string, remove func(context.Context, string) error) {
		d.Hide()
		if ctx.Err() != nil {
			return
		}
		c := dialog.NewConfirm(label+"?", message, func(ok bool) {
			if ok {
				g.changeSystem(ctx, s.SystemId, label, remove, refreshList, appendStatus)
			}
		}, win)
		c.SetConfirmText(label)
		c.SetConfirmImportance(widget.DangerImportance)
		c.SetDismissText("Cancel")
		showSystemDialog(ctx, c)
	}

	content := container.NewVBox(widget.NewLabelWithStyle(s.SystemId, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))
	var versions []string
	for _, v := range s.Versions {
		if v.Version != "" {
			versions = append(versions, v.Version)
		}
	}
	if len(versions) == 0 && s.Version != "" {
		versions = append(versions, s.Version)
	}
	if len(versions) > 0 {
		selectVersion := widget.NewSelect(versions, nil)
		selectVersion.SetSelected(versions[0])
		remove := widget.NewButtonWithIcon("Delete version…", theme.DeleteIcon(), func() {
			version := selectVersion.Selected
			confirm("Delete version", "Remove version "+version+" of "+s.SystemId+" from the update service?", func(ctx context.Context, sig string) error {
				return api.DeleteSystemVersion(ctx, s.SystemId, version, sig)
			})
		})
		content.Add(container.NewHBox(selectVersion, remove))
		content.Add(widget.NewSeparator())
	}

	removeAll := widget.NewButtonWithIcon("Delete entire system…", theme.DeleteIcon(), func() {
		confirm("Delete entire system", "Permanently remove "+s.SystemId+" and all its versions from the update service?", func(ctx context.Context, sig string) error {
			return api.DeleteSystem(ctx, s.SystemId, sig)
		})
	})
	removeAll.Importance = widget.DangerImportance
	content.Add(removeAll)
	d = dialog.NewCustom("Remove from update service", "Cancel", content, win)
	showSystemDialog(ctx, d)
}

func (g *GUIApp) showEditDialog(sys api.SystemItem, win fyne.Window, refreshList func(), appendStatus func(string, ...any)) {
	ctx := g.publisherContext
	if ctx == nil || ctx.Err() != nil {
		return
	}
	if strings.TrimSpace(sys.LatestMetadataVersion()) == "" {
		dialog.ShowError(errors.New("reload the update service to retrieve the latest version"), win)
		return
	}
	items, changes := systemEditForm(sys)
	d := dialog.NewForm("Edit update service details", "Save changes", "Cancel", items, func(ok bool) {
		if !ok || ctx.Err() != nil {
			return
		}
		patch := changes()
		if patch.Empty() {
			appendStatus("No changes to %s", sys.SystemId)
			return
		}
		g.changeSystem(ctx, sys.SystemId, "Save changes", func(ctx context.Context, sig string) error {
			return api.PatchSystem(ctx, sys.SystemId, sig, patch)
		}, refreshList, appendStatus)
	}, win)
	showSystemDialog(ctx, d)
}

func systemEditForm(sys api.SystemItem) ([]*widget.FormItem, func() api.SystemMetadataPatch) {
	name := func(value string) *widget.Entry {
		entry := widget.NewEntry()
		entry.SetText(value)
		entry.Validator = func(text string) error {
			if text != value && strings.TrimSpace(text) == "" {
				return errors.New("this name cannot be cleared")
			}
			return nil
		}
		return entry
	}
	multiline := func(value string) *widget.Entry {
		entry := widget.NewMultiLineEntry()
		entry.SetMinRowsVisible(2)
		entry.SetText(value)
		return entry
	}
	display := name(sys.DisplayName)
	description := multiline(sys.Description)
	description.Wrapping = fyne.TextWrapWord
	items := []*widget.FormItem{
		widget.NewFormItem("System ID", widget.NewLabel(sys.SystemId)),
		widget.NewFormItem("Latest version", widget.NewLabel(sys.LatestMetadataVersion())),
		widget.NewFormItem("Display name", display),
		widget.NewFormItem("Description", description),
	}
	var minimum, target, source, content *widget.Entry
	var core *widget.Check
	if !sys.IsInstallerUpdate() {
		minimum = widget.NewEntry()
		minimum.SetPlaceHolder("e.g. 1.0.0")
		minimum.SetText(sys.MinimumCoreVersion)
		items = append(items, widget.NewFormItem("Minimum Core version", minimum))
	}
	if sys.IsPackUpdate() {
		source = multiline(strings.Join(sys.SourcePaths, "\n"))
		content = multiline(strings.Join(sys.ContentPaths, "\n"))
		core = widget.NewCheck("Core system", nil)
		core.SetChecked(sys.IsCoreSystem)
		items = append(items,
			widget.NewFormItem("Source paths", source),
			widget.NewFormItem("Content paths", content),
			widget.NewFormItem("", widget.NewLabel("One path per line. Clear a list to remove its paths.")),
			widget.NewFormItem("", core),
		)
	} else if sys.IsPluginUpdate() {
		target = name(sys.TargetPluginName)
		items = append(items, widget.NewFormItem("Target plugin", target))
	}

	changed := func(entry *widget.Entry, original string) *string {
		if entry == nil || entry.Text == original {
			return nil
		}
		text := strings.TrimSpace(entry.Text)
		if text == strings.TrimSpace(original) {
			return nil
		}
		return &text
	}
	return items, func() api.SystemMetadataPatch {
		patch := api.SystemMetadataPatch{
			MetadataVersion:    sys.LatestMetadataVersion(),
			DisplayName:        changed(display, sys.DisplayName),
			Description:        changed(description, sys.Description),
			MinimumCoreVersion: changed(minimum, sys.MinimumCoreVersion),
			TargetPluginName:   changed(target, sys.TargetPluginName),
		}
		if core != nil {
			if checked := core.Checked; checked != sys.IsCoreSystem {
				patch.IsCoreSystem = &checked
			}
			patch.SourcePaths = changedPaths(source.Text, sys.SourcePaths)
			patch.ContentPaths = changedPaths(content.Text, sys.ContentPaths)
		}
		return patch
	}
}

func changedPaths(text string, original []string) []string {
	if text == strings.Join(original, "\n") {
		return nil
	}
	paths := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		if path := strings.TrimSpace(line); path != "" {
			paths = append(paths, path)
		}
	}
	if slices.Equal(paths, original) {
		return nil
	}
	return paths
}

func (g *GUIApp) changeSystem(session context.Context, systemID, action string, apply func(context.Context, string) error, refreshList func(), appendStatus func(string, ...any)) {
	if session == nil || session.Err() != nil || session != g.publisherContext || g.releaseBrowser == nil {
		return
	}
	g.releaseBrowser.signed(func(ctx context.Context, sign func(string) (string, error)) (func(), error) {
		appendStatus("%s · %s · Requesting publisher challenge", systemID, action)
		challenge, err := api.RequestPublishChallenge(ctx, systemID)
		if err != nil {
			return nil, err
		}
		sig, err := sign(challenge.Challenge)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := apply(ctx, sig); err != nil {
			return nil, err
		}
		return func() {
			appendStatus("%s · %s completed", systemID, action)
			if refreshList != nil {
				refreshList()
			}
		}, nil
	})
}

//go:build cgo

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"gorgeous-installer/internal/integrationpack"
)

func adjacentIntegrationPack(dir string) string {
	files, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	candidate := ""
	for _, file := range files {
		if !file.IsDir() && strings.EqualFold(filepath.Ext(file.Name()), ".zip") {
			if candidate != "" {
				return ""
			}
			candidate = filepath.Join(dir, file.Name())
		}
	}
	if candidate != "" {
		if _, err := integrationpack.Preview(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func buildIntegrationPanel(win fyne.Window, initialArchive, initialProject string) fyne.CanvasObject {
	var archive string
	var selected integrationpack.Manifest
	var busy bool
	name := canvas.NewText("Choose an Integration Pack", gtTextPrimary)
	name.TextSize = 22
	name.TextStyle = fyne.TextStyle{Bold: true}
	summary := widget.NewLabel("")
	summary.Wrapping = fyne.TextWrapWord
	details := widget.NewLabel("")
	details.Wrapping = fyne.TextWrapWord
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	project := widget.NewEntry()
	project.SetPlaceHolder("Select or paste a .uproject file")
	project.SetText(initialProject)
	actions := make([]*widget.Button, 0, 4)
	refresh := func() {
		ready := archive != "" && strings.TrimSpace(project.Text) != "" && !busy
		for _, button := range actions {
			if ready {
				button.Enable()
			} else {
				button.Disable()
			}
		}
	}
	selectArchive := func(file string) {
		m, err := integrationpack.Preview(file)
		if err != nil {
			archive = ""
			selected = integrationpack.Manifest{}
			name.Text = "Choose an Integration Pack"
			name.Refresh()
			summary.SetText("")
			details.SetText("")
			refresh()
			status.SetText(fmt.Sprintf("Cannot open %s: %v", filepath.Base(file), err))
			return
		}
		selected = m
		archive = file
		name.Text = m.Name
		name.Refresh()
		summary.SetText(m.Description)
		var requires []string
		for _, r := range m.Requirements {
			label := r.PluginName + " / " + r.SystemID
			if r.MinimumVersion != "" {
				label += " ≥ " + r.MinimumVersion
			}
			requires = append(requires, label)
		}
		metadata := fmt.Sprintf("%s   ·   %s   ·   UE %s", m.PluginName, m.Version, strings.Join(m.SupportedEngineVersions, ", "))
		if len(requires) > 0 {
			metadata += "\nRequires " + strings.Join(requires, ", ")
		}
		details.SetText(metadata)
		status.SetText("Opened " + filepath.Base(file))
		refresh()
	}
	browse := func(ext string, selectedFile func(string)) {
		d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
			if err != nil {
				status.SetText(err.Error())
				return
			}
			if r == nil {
				return
			}
			file := normalizeURIPath(r.URI())
			r.Close()
			selectedFile(file)
		}, win)
		d.SetFilter(storage.NewExtensionFileFilter([]string{ext}))
		d.Show()
	}
	open := widget.NewButtonWithIcon("Open ZIP…", theme.FolderOpenIcon(), func() { browse(".zip", selectArchive) })
	chooseProject := widget.NewButtonWithIcon("Browse…", theme.FolderOpenIcon(), func() { browse(".uproject", project.SetText) })
	project.OnChanged = func(string) { refresh() }
	actionRow := container.NewHBox()
	for _, action := range []string{"install", "check", "reinstall", "remove"} {
		label := map[string]string{"install": "Install", "check": "Check", "reinstall": "Reinstall", "remove": "Remove"}[action]
		button := widget.NewButton(label, func() {
			file, path, owner, packName := archive, strings.TrimSpace(project.Text), selected.PluginName, selected.Name
			start := func() {
				busy = true
				refresh()
				open.Disable()
				chooseProject.Disable()
				project.Disable()
				status.SetText(fmt.Sprintf("%s · %s", label, packName))
				go func() {
					err := integrationpack.Run(file, path, owner, action)
					fyne.Do(func() {
						busy = false
						open.Enable()
						chooseProject.Enable()
						project.Enable()
						refresh()
						if err != nil {
							status.SetText(err.Error())
							return
						}
						status.SetText(fmt.Sprintf("%s complete · %s", label, packName))
					})
				}()
			}
			if action == "remove" {
				dialog.ShowConfirm("Remove "+packName+"?", fmt.Sprintf("Remove this pack from %s in %s? Required systems stay installed.", owner, path), func(ok bool) {
					if ok {
						start()
					}
				}, win)
				return
			}
			start()
		})
		if action == "install" {
			button.Importance = widget.HighImportance
		}
		actions = append(actions, button)
		actionRow.Add(button)
	}
	refresh()
	if initialArchive != "" {
		selectArchive(initialArchive)
	}
	projectRow := container.NewBorder(nil, nil, nil, chooseProject, project)
	content := container.NewVBox(container.NewBorder(nil, nil, nil, open, name), summary, details, widget.NewSeparator(),
		widget.NewLabelWithStyle("Unreal project", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), projectRow, actionRow, status)
	return container.NewPadded(container.NewBorder(newGTCard("Integration Packs", "Local installation", content), nil, nil, nil, layout.NewSpacer()))
}

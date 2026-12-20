//go:build cgo

package ui

import (
	"fmt"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"strings"

	"gorgeous-installer/internal/api"
)

func (g *GUIApp) buildManageContentSection(win fyne.Window, appendStatus func(string, ...any)) fyne.CanvasObject {
	packs, plugins, installers := container.NewVBox(), container.NewVBox(), container.NewVBox()
	tabs := container.NewAppTabs(
		container.NewTabItem("Systems", container.NewVScroll(packs)),
		container.NewTabItem("Plugins", container.NewVScroll(plugins)),
		container.NewTabItem("Installer", container.NewVScroll(installers)))
	status := newGTLabel("Refresh to retrieve published releases.")
	refresh := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), nil)
	var refreshAll func()
	render := func(list *fyne.Container, systems []api.SystemItem) {
		list.RemoveAll()
		if len(systems) == 0 {
			list.Add(widget.NewLabel("No published releases."))
		}
		for _, s := range systems {
			edit := widget.NewButtonWithIcon("Edit", theme.DocumentCreateIcon(), func() { g.showEditDialog(s, win, refreshAll, appendStatus) })
			remove := widget.NewButtonWithIcon("Delete", theme.DeleteIcon(), func() { g.showDeleteDialog(s, win, refreshAll, appendStatus) })
			remove.Importance = widget.DangerImportance
			name := releaseText(s.DisplayName)
			name.TextStyle = fyne.TextStyle{Bold: true}
			header := container.NewBorder(nil, nil, nil, container.NewHBox(edit, remove), container.NewVBox(name, releaseText(s.SystemId+"  ·  "+s.Version)))
			body := container.NewVBox(header)
			if len(s.Versions) > 0 {
				details := container.NewVBox()
				for _, v := range s.Versions {
					label := v.Version
					if v.IsMasterUpdate {
						label += "  ·  master"
					}
					details.Add(widget.NewLabel(label))
				}
				body.Add(widget.NewAccordion(widget.NewAccordionItem(fmt.Sprintf("Versions (%d)", len(s.Versions)), details)))
			}
			list.Add(newGTRoundedSurface(gtBg1, 10, container.NewPadded(body)))
		}
	}
	refreshAll = func() {
		refresh.Disable()
		setCanvasText(status, "Retrieving releases…")
		go func() {
			systems, err := api.GetAllSystems()
			fyne.Do(func() {
				refresh.Enable()
				if err != nil {
					setCanvasText(status, "Could not retrieve releases")
					dialog.ShowError(err, win)
					return
				}
				render(packs, filterPacks(systems))
				render(plugins, filterPluginUpdates(systems))
				render(installers, filterInstallerUpdates(systems))
				setCanvasText(status, fmt.Sprintf("%d published entries", len(systems)))
			})
		}()
	}
	refresh.OnTapped = refreshAll
	return container.NewPadded(container.NewBorder(container.NewBorder(nil, nil, status, refresh), nil, nil, nil, tabs))
}

func filterPacks(systems []api.SystemItem) []api.SystemItem {
	var result []api.SystemItem
	for _, s := range systems {
		if s.IsPackUpdate() {
			result = append(result, s)
		}
	}
	return result
}

func filterInstallerUpdates(systems []api.SystemItem) []api.SystemItem {
	var result []api.SystemItem
	for _, s := range systems {
		if s.IsInstallerUpdate() {
			result = append(result, s)
		}
	}
	return result
}

func filterPluginUpdates(systems []api.SystemItem) []api.SystemItem {
	var result []api.SystemItem
	for _, s := range systems {
		if s.IsPluginUpdate() {
			result = append(result, s)
		}
	}
	return result
}

func (g *GUIApp) showDeleteDialog(s api.SystemItem, win fyne.Window, refreshList func(), appendStatus func(string, ...any)) {
	var versionOptions []string
	for _, v := range s.Versions {
		versionOptions = append(versionOptions, v.Version)
	}

	var d dialog.Dialog
	content := container.NewVBox()

	if len(versionOptions) > 0 {
		verSelect := widget.NewSelect(versionOptions, nil)
		verSelect.SetSelected(versionOptions[0])

		delVerBtn := widget.NewButtonWithIcon("Delete Version", theme.DeleteIcon(), func() {
			d.Hide()
			dialog.ShowConfirm("Confirm", "Delete version "+verSelect.Selected+"?", func(b bool) {
				if b {
					g.deleteSystemVersion(win, s.SystemId, verSelect.Selected, refreshList, appendStatus)
				}
			}, win)
		})

		content.Add(widget.NewLabel("Select a specific version to delete:"))
		content.Add(container.NewHBox(verSelect, delVerBtn))
		content.Add(widget.NewLabelWithStyle("OR", fyne.TextAlignCenter, fyne.TextStyle{Bold: true}))
	}

	delSysBtn := widget.NewButtonWithIcon("Delete ENTIRE System", theme.DeleteIcon(), func() {
		d.Hide()
		dialog.ShowConfirm("Confirm", "Delete system "+s.SystemId+"?", func(b bool) {
			if b {
				g.deleteSystem(win, s.SystemId, refreshList, appendStatus)
			}
		}, win)
	})
	delSysBtn.Importance = widget.DangerImportance

	content.Add(widget.NewLabel("Delete the ENTIRE system and all its versions:"))
	content.Add(delSysBtn)

	d = dialog.NewCustom("Delete System or Version", "Cancel", content, win)
	d.Show()
}

func (g *GUIApp) showEditDialog(sys api.SystemItem, win fyne.Window, refreshList func(), appendStatus func(string, ...any)) {
	targetPluginEntry := widget.NewEntry()
	targetPluginEntry.SetText(sys.TargetPluginName)

	displayNameEntry := widget.NewEntry()
	displayNameEntry.SetText(sys.DisplayName)

	descEntry := widget.NewMultiLineEntry()
	descEntry.SetText(sys.Description)

	minCoreEntry := widget.NewEntry()
	minCoreEntry.SetText(sys.MinimumCoreVersion)
	minCoreEntry.SetPlaceHolder("e.g., 1.0.0")

	sourcePathsEntry := widget.NewMultiLineEntry()
	for _, p := range sys.SourcePaths {
		sourcePathsEntry.SetText(sourcePathsEntry.Text + p + "\n")
	}
	sourcePathsEntry.SetPlaceHolder("One path per line")

	contentPathsEntry := widget.NewMultiLineEntry()
	for _, p := range sys.ContentPaths {
		contentPathsEntry.SetText(contentPathsEntry.Text + p + "\n")
	}
	contentPathsEntry.SetPlaceHolder("One path per line")

	var versionOptions []string
	for _, v := range sys.Versions {
		versionOptions = append(versionOptions, v.Version)
	}
	if len(versionOptions) == 0 {
		versionOptions = append(versionOptions, "None")
	}

	versionSelector := widget.NewSelect(versionOptions, nil)
	versionSelector.SetSelected(versionOptions[0])
	promoteCheck := widget.NewCheck("Set as Master Update", nil)
	promoteCheck.SetChecked(true)

	isCoreCheck := widget.NewCheck("Is Core System", nil)
	isCoreCheck.SetChecked(sys.IsCoreSystem)

	formItems := []*widget.FormItem{
		widget.NewFormItem("System ID (Locked)", widget.NewLabel(sys.SystemId)),
		widget.NewFormItem("Display Name", displayNameEntry),
		widget.NewFormItem("Description", descEntry),
	}

	isInstaller := sys.IsInstallerUpdate()
	isPack := sys.IsPackUpdate()
	isPlugin := sys.IsPluginUpdate()

	if !isInstaller {
		formItems = append(formItems, widget.NewFormItem("Minimum Core Version", minCoreEntry))
	}

	if isPack {
		formItems = append(formItems,
			widget.NewFormItem("Source Paths", sourcePathsEntry),
			widget.NewFormItem("Content Paths", contentPathsEntry),
			widget.NewFormItem("Core Setup", isCoreCheck),
		)
	} else if isPlugin {
		formItems = append(formItems, widget.NewFormItem("Target Plugin Name", targetPluginEntry))
	}

	formItems = append(formItems, widget.NewFormItem("Promote Version", container.NewVBox(versionSelector, promoteCheck)))

	dialog.ShowForm("Edit System "+sys.SystemId, "Save", "Cancel", formItems, func(b bool) {
		if b {
			regData := api.SystemRegistrationData{
				DisplayName:        displayNameEntry.Text,
				Description:        descEntry.Text,
				IsCoreSystem:       isCoreCheck.Checked,
				MinimumCoreVersion: minCoreEntry.Text,
			}
			if isPlugin {
				regData.TargetPluginName = targetPluginEntry.Text
			}
			if isPack {
				regData.SourcePaths = parsePaths(sourcePathsEntry.Text)
				regData.ContentPaths = parsePaths(contentPathsEntry.Text)
			}

			doPromote := promoteCheck.Checked
			selectedVer := versionSelector.Selected

			go func() {
				g.patchSystem(win, sys.SystemId, regData, appendStatus)

				if doPromote && selectedVer != "None" {
					appendStatus("Promoting %s v%s to Master Update...", sys.SystemId, selectedVer)
					err := api.PromoteSystemVersion(sys.SystemId, selectedVer)
					if err != nil {
						appendStatus("Failed to promote update: %v", err)
					} else {
						appendStatus("Successfully promoted %s v%s", sys.SystemId, selectedVer)
					}
				}

				fyne.Do(func() {
					refreshList()
				})
			}()
		}
	}, win)
}

func parsePaths(text string) []string {
	var result []string
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func (g *GUIApp) patchSystem(win fyne.Window, systemId string, regData api.SystemRegistrationData, appendStatus func(string, ...any)) {
	appendStatus("Fetching challenge for editing %s...", systemId)
	challenge, err := api.GetPublishChallenge(systemId)
	if err != nil {
		appendStatus("Error fetching challenge: %v", err)
		return
	}

	appendStatus("Please touch your YubiKey to sign the edit request...")
	sig, err := g.performPIVSign(win, challenge, appendStatus, nil)
	if err != nil {
		appendStatus("Failed to sign challenge: %v", err)
		return
	}

	err = api.PatchSystem(systemId, sig, regData)
	if err != nil {
		appendStatus("Failed to update system: %v", err)
		return
	}
	appendStatus("Successfully updated %s", systemId)
}

func (g *GUIApp) deleteSystem(win fyne.Window, systemId string, refreshList func(), appendStatus func(string, ...any)) {
	go func() {
		appendStatus("Fetching challenge for deleting %s...", systemId)
		challenge, err := api.GetPublishChallenge(systemId)
		if err != nil {
			appendStatus("Error fetching challenge: %v", err)
			return
		}

		appendStatus("Please touch your YubiKey to sign the delete request...")
		sig, err := g.performPIVSign(win, challenge, appendStatus, nil)
		if err != nil {
			appendStatus("Failed to sign challenge: %v", err)
			return
		}

		err = api.DeleteSystem(systemId, sig)
		if err != nil {
			appendStatus("Failed to delete system: %v", err)
			return
		}
		appendStatus("Successfully deleted %s", systemId)
		if refreshList != nil {
			refreshList()
		}
	}()
}

func (g *GUIApp) deleteSystemVersion(win fyne.Window, systemId, version string, refreshList func(), appendStatus func(string, ...any)) {
	go func() {
		appendStatus("Fetching challenge for deleting %s v%s...", systemId, version)
		challenge, err := api.GetPublishChallenge(systemId)
		if err != nil {
			appendStatus("Error fetching challenge: %v", err)
			return
		}

		appendStatus("Please touch your YubiKey to sign the version delete request...")
		sig, err := g.performPIVSign(win, challenge, appendStatus, nil)
		if err != nil {
			appendStatus("Failed to sign challenge: %v", err)
			return
		}

		err = api.DeleteSystemVersion(systemId, version, sig)
		if err != nil {
			appendStatus("Failed to delete version: %v", err)
			return
		}
		appendStatus("Successfully deleted %s v%s", systemId, version)
		if refreshList != nil {
			refreshList()
		}
	}()
}

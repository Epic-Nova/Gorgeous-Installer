//go:build cgo

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gorgeous-installer/internal/installer"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// buildExamplePublisherPanel builds versioned standalone installers without a plugin manifest.
func (g *GUIApp) buildExamplePublisherPanel(win fyne.Window, appendStatus func(string, ...any)) fyne.CanvasObject {
	name := widget.NewEntry()
	name.SetPlaceHolder("e.g. GorgeousLoadingScreenExample")
	kind := widget.NewSelect([]string{"Content Example", "Project Example", "Game Feature Plugin"}, nil)
	kind.SetSelected("Content Example")
	version := widget.NewEntry()
	version.SetPlaceHolder("e.g. 5.7")
	source := widget.NewEntry()
	source.SetPlaceHolder("Content folder (contents only), or full project folder")
	var versions []versionEntry
	rows := container.NewVBox()
	var refresh func()
	refresh = func() {
		rows.Objects = nil
		for idx, v := range versions {
			index := idx
			rows.Add(container.NewBorder(nil, nil, nil, widget.NewButton("Remove", func() {
				versions = append(versions[:index], versions[index+1:]...)
				refresh()
			}), releaseText(fmt.Sprintf("UE %s  ·  %s", v.ueVer, v.sourcePath))))
		}
		rows.Refresh()
	}
	kind.OnChanged = func(string) { versions = nil; refresh() }
	add := widget.NewButton("Add version", func() {
		ue := strings.TrimSpace(version.Text)
		if !regexp.MustCompile(`^\d+\.\d+$`).MatchString(ue) {
			dialog.ShowError(fmt.Errorf("enter a UE version such as 5.7"), win)
			return
		}
		dir, err := filepath.Abs(strings.TrimSpace(source.Text))
		if strings.TrimSpace(source.Text) == "" {
			err = fmt.Errorf("select a source folder")
		}
		if err == nil {
			var info os.FileInfo
			info, err = os.Stat(dir)
			if err == nil && !info.IsDir() {
				err = fmt.Errorf("source must be a directory")
			}
		}
		if err == nil {
			packType := "content-example"
			if kind.Selected == "Game Feature Plugin" {
				packType = "game-feature-example"
			} else if kind.Selected == "Project Example" {
				packType = "project-example"
			}
			err = installer.ValidateExamplePayload(packType, dir)
		}
		if err != nil {
			dialog.ShowError(err, win)
			return
		}
		for _, v := range versions {
			if v.ueVer == ue {
				dialog.ShowError(fmt.Errorf("UE %s is already mapped; remove it first", ue), win)
				return
			}
		}
		versions = append(versions, versionEntry{ueVer: ue, sourcePath: dir})
		refresh()
	})
	build := widget.NewButton("Build standalone installers", func() {
		id := strings.TrimSpace(name.Text)
		if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`).MatchString(id) {
			dialog.ShowError(fmt.Errorf("use letters, numbers, underscores or hyphens for the example name"), win)
			return
		}
		if len(versions) == 0 {
			dialog.ShowError(fmt.Errorf("add at least one UE version"), win)
			return
		}
		snapshot := append([]versionEntry(nil), versions...)
		g.showOfflinePublisherDialog(win, kind.Selected, &SystemManifest{ID: id, Name: id}, snapshot, "", "", appendStatus)
	})
	build.Importance = widget.HighImportance
	help := releaseText("")
	kind.OnChanged = func(s string) {
		versions = nil
		refresh()
		switch s {
		case "Content Example":
			help.SetText("Choose the contents of the Content folder. Keep asset paths and dependencies intact for existing projects.")
		case "Project Example":
			help.SetText("Choose a complete Unreal project. The installer will require an empty destination directory.")
		case "Game Feature Plugin":
			help.SetText("Choose a content-only Game Feature plugin with an Active built-in state.")
		}
	}
	kind.OnChanged(kind.Selected)
	left := releaseSection("Example source", container.NewVBox(
		container.New(layout.NewFormLayout(),
			newGTLabel("Example"), name,
			newGTLabel("Package"), kind,
			newGTLabel("UE version"), version,
			newGTLabel("Source"), releasePath(win, source)),
		help, add))
	right := releaseSection("Standalone installers", container.NewVBox(rows, build))
	return container.NewPadded(container.NewGridWithColumns(2, left, right))
}

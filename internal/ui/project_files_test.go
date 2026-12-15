//go:build cgo

package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"gorgeous-installer/internal/settings"
)

func TestProjectFileModeSelector(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	for stored, want := range map[string]string{"": "Fast", settings.ProjectFilesFast: "Fast", settings.ProjectFilesMinimal: "Minimal", settings.ProjectFilesFull: "Full"} {
		selectMode := projectFilesSelector(stored)
		if selectMode.Selected != want {
			t.Errorf("stored mode %q displayed as %q, want %q", stored, selectMode.Selected, want)
		}
	}
}

func TestProjectActionsForExplorerSelection(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	card, selectProject := (&GUIApp{}).projectFileActions()
	if card.Visible() {
		t.Fatal("project actions visible with no project")
	}
	selectProject(`C:\Outside Search Paths\Ünicode.UPROJECT`)
	if !card.Visible() {
		t.Fatal("Explorer selection did not show project actions")
	}
	selectProject(`C:\Other Folder`)
	if card.Visible() {
		t.Fatal("stale project actions after selecting a directory")
	}
}

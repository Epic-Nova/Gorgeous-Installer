//go:build cgo

package ui

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestIntegrationPackWindowLoadsSidecarAndRequiresProject(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "Interaction.zip")
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	marker, err := z.Create("IntegrationPack.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = marker.Write([]byte(`{"PackType":"integration-pack","SystemId":"InteractionBridge","Name":"Story interaction","Description":"Item events","PluginName":"Story","Version":"Dev","ExtendsSystemIds":["Interaction"],"SupportedEngineVersions":["5.7"],"PayloadPaths":["Source/StorySystemIntegrations/Public/Interaction"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}

	if got := adjacentIntegrationPack(dir); got != file {
		t.Fatalf("expected sidecar %s, got %s", file, got)
	}
	application := test.NewApp()
	defer application.Quit()
	window := application.NewWindow("Integration Packs")
	defer window.Close()
	window.SetContent(buildIntegrationPanel(window, file, ""))
	var title bool
	var project *widget.Entry
	buttons := map[string]*widget.Button{}
	var visit func(fyne.CanvasObject)
	visit = func(obj fyne.CanvasObject) {
		switch w := obj.(type) {
		case *fyne.Container:
			for _, child := range w.Objects {
				visit(child)
			}
		case *canvas.Text:
			if w.Text == "Story interaction" {
				title = true
			}
		case *widget.Entry:
			project = w
		case *widget.Button:
			buttons[w.Text] = w
		}
	}
	visit(window.Content())
	if !title || project == nil || buttons["Open ZIP…"] == nil || buttons["Install"] == nil || !buttons["Install"].Disabled() {
		t.Fatal("panel must show the selected pack and wait for an explicit project")
	}
	project.SetText(filepath.Join(dir, "Game.uproject"))
	for _, name := range []string{"Check", "Install", "Reinstall", "Remove"} {
		if buttons[name] == nil || buttons[name].Disabled() {
			t.Errorf("action %s unavailable", name)
		}
	}
	if err = os.WriteFile(filepath.Join(dir, "another.zip"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if adjacentIntegrationPack(dir) != "" {
		t.Fatal("ambiguous ZIP selection")
	}
}

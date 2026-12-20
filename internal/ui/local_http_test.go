//go:build cgo

package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/settings"
)

func TestLocalMetadataDeveloperSettings(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	location, err := settings.ConfigFilePath()
	if rel, relErr := filepath.Rel(dir, location); err != nil || relErr != nil || !filepath.IsLocal(rel) {
		t.Fatal("settings not isolated")
	}
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Settings")
	defer win.Close()
	g := &GUIApp{win: win}
	defer api.ConfigureLocalHTTP(false, false)
	for _, native := range []bool{false, true} {
		cfg := settings.DefaultSettings()
		cfg.InstalledNatively = native
		cfg.BinDevMode, cfg.DevMode = !native, native
		cfg.ForceHTTP = true
		panel, network := g.buildSettingsPanel(win, t.Errorf, cfg)
		var local, dev *widget.Check
		for _, check := range prepareControls[*widget.Check](panel) {
			if check.Text == "Use local HTTP API (port 8080)" {
				local = check
			}
			if strings.HasPrefix(check.Text, "Enable Developer Mode") && strings.Contains(check.Text, "Standalone Installer") == native {
				dev = check
			}
		}
		if dev == nil || local == nil || local.Visible() || !local.Checked || !cfg.ForceHTTP {
			t.Fatal("the current installation must control the local development option")
		}
		dev.SetChecked(true)
		if !local.Visible() || local.Disabled() {
			t.Fatal("active developer mode should expose the local API option")
		}
		local.SetChecked(false)
		if cfg.ForceHTTP {
			t.Fatal("cannot disable local HTTP")
		}
		local.SetChecked(true)
		if !cfg.ForceHTTP {
			t.Fatal("cannot enable local HTTP")
		}
		if err := saveInstallerPreferences(cfg); err != nil {
			t.Fatal(err)
		}
		if !api.LocalHTTPEnabled() {
			t.Fatal("saved local API selection not applied")
		}
		local.SetChecked(false)
		network.SetChecked(true)
		persisted, err := settings.LoadSettings()
		if err != nil || !persisted.ForceHTTP || !persisted.AllowNetwork {
			t.Fatalf("consent changed unrelated preferences: %v", err)
		}
		dev.SetChecked(false)
		if local.Visible() {
			t.Fatal("HTTP preference available outside active developer mode")
		}
		if err := saveInstallerPreferences(cfg); err != nil {
			t.Fatal(err)
		}
		if api.LocalHTTPEnabled() {
			t.Fatal("disabling local API did not take effect")
		}
	}
}

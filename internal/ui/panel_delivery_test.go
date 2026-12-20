//go:build cgo

package ui

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"gorgeous-installer/internal/publishing"
)

func TestPublisherDestinationsAreLocalAndBindSidecars(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	path := filepath.Join(t.TempDir(), "Installer.zip")
	data := releaseZIPFixture(t, false)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".sha256", []byte(fmt.Sprintf("%x *Installer.zip\n", sha256.Sum256(data))), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		request deliveryInput
		prefix  string
	}{
		{deliveryInput{deliveryPublic, path, "GorgeousLoadingScreens", "", ""}, "public/demos/GorgeousLoadingscreens/"},
		{deliveryInput{deliverySystem, path, "GorgeousCore", "GT-C-1-Beta-1-General", ""}, "systems/GorgeousCore/vGT-C-1-Beta-1-General/"},
		{deliveryInput{deliveryIntegration, path, "GorgeousCore", "v1", "Interaction"}, "integration-packs/GorgeousCore/Interaction/v1/"},
	} {
		p, err := planDelivery(tt.request)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.keys, []string{tt.prefix + "Installer.zip", tt.prefix + "Installer.zip.sha256"}) {
			t.Fatal(p.keys)
		}
	}
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := planDelivery(deliveryInput{deliveryPublic, path, "GorgeousLoadingScreens", "", ""}); err == nil {
		t.Fatal("mismatched checksum accepted")
	}
}

func TestPublisherDashboardLoadsPreparedProfileOffline(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	dir := t.TempDir()
	path := filepath.Join(dir, "GorgeousPublish.json")
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", path)
	c := publishing.Default()
	c.Name = "Loading Screens"
	c.Slug = "GorgeousLoadingscreens"
	c.Plugin = "GorgeousLoadingScreens/GorgeousLoadingScreens.uplugin"
	c.First = "5.4"
	c.Items = []publishing.Item{
		{Name: "Startup demo", Kind: "demo", Path: "Startup/Startup.uproject", Engine: "5.4"},
		{Name: "Loading Screens Lab", Kind: "example", Path: "Lab/Export.ps1", Engine: "5.4", Platforms: []string{"Windows"}},
	}
	if err := publishing.Save(path, c); err != nil {
		t.Fatal(err)
	}
	app := test.NewApp()
	defer app.Quit()
	app.Settings().SetTheme(theme.DarkTheme())
	win := app.NewWindow("Publisher")
	defer win.Close()
	g := &GUIApp{win: win}
	publisher := g.buildPublisherPanel(win, func(string, ...any) {}, func() {})
	prepare := (&preparePanel{win: win, onRelease: g.linkPreparedProfile}).view()
	if g.deliveryProfile.Text != filepath.Join(dir, c.Output, "release.json") || g.deliveryFields.plugin.Text != c.Slug ||
		g.registrationProfile.Text != g.deliveryProfile.Text || g.registrationFields.plugin.Text != c.Slug || g.registryFields.plugin.Text != c.Slug {
		t.Fatal("release path and slug must follow the profile")
	}
	for _, page := range []struct {
		name    string
		content fyne.CanvasObject
	}{{"Prepare", prepare}, {"Publisher", publisher}} {
		win.SetContent(newGTRoundedSurface(gtBg0, 14, container.NewPadded(page.content)))
		win.Resize(fyne.NewSize(950, 660))
		if size := win.Content().MinSize(); size.Width > 920 || size.Height > 600 {
			t.Errorf("%s requires too much space: %v", page.name, size)
		}
	}
}

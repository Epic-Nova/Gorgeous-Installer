//go:build cgo

package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"gorgeous-installer/internal/publishing"
)

func prepareControls[T fyne.CanvasObject](obj fyne.CanvasObject) []T {
	var result []T
	var visit func(fyne.CanvasObject)
	visit = func(o fyne.CanvasObject) {
		if item, ok := o.(T); ok {
			result = append(result, item)
			return
		}
		switch item := o.(type) {
		case *fyne.Container:
			for _, child := range item.Objects {
				visit(child)
			}
		case *container.ThemeOverride:
			visit(item.Content)
		case *widget.PopUp:
			visit(item.Content)
		case *container.Scroll:
			visit(item.Content)
		}
	}
	visit(obj)
	return result
}

func TestPreparePlatformRulesAndProfileOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GorgeousPublish.json")
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", path)
	cfg := publishing.Default()
	cfg.Name = "Bridge"
	cfg.First, cfg.Last = "5.4", "5.5"
	cfg.EngineRoot = "Engines"
	cfg.Plugin = "Bridge.uplugin"
	cfg.Platforms = []string{"Windows", "Android"}
	cfg.RemoteTargets = map[string]string{"Mac": "build-mac", "Mac@5.9": "next"}
	cfg.RemoteEngineRoots = map[string]string{"Mac": "/Users/Shared/Epic Games"}
	cfg.SDKPaths = map[string]string{"Win64": "sdk"}
	if err := os.WriteFile(filepath.Join(dir, cfg.Plugin), []byte(`{"SupportedTargetPlatforms":["Win64","Mac","Custom"],"Modules":[{"Name":"Bridge","Type":"Runtime","PlatformDenyList":["Linux"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishing.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Build")
	defer win.Close()
	p := &preparePanel{win: win}
	win.SetContent(p.view())
	win.Resize(fyne.NewSize(950, 660))
	if !reflect.DeepEqual(cfg, p.config()) {
		t.Fatalf("profile changed on load: %+v", p.config())
	}
	if !strings.Contains(p.log.Text, "Android is blocked") {
		t.Fatalf("selected conflict hidden: %s", p.log.Text)
	}
	test.Tap(p.check)
	if p.reviewed || !p.build.Disabled() {
		t.Fatal("preflight accepted a denied target")
	}
	checks := map[string]*widget.Check{}
	for _, c := range prepareControls[*widget.Check](p.platforms.grid) {
		checks[c.Text] = c
	}
	for _, name := range []string{"Windows", "Linux", "Custom", "Android", "Mac"} {
		if checks[name] == nil {
			t.Fatalf("missing checkbox for %s", name)
		}
	}
	if !checks["Linux"].Disabled() || checks["Custom"].Disabled() || checks["Android"].Disabled() {
		t.Fatal("denied or missing SDK state is incorrect")
	}
	test.Tap(checks["Android"])
	if !checks["Android"].Disabled() || slices.Contains(p.config().Platforms, "Android") {
		t.Fatal("explicit conflict was not removable")
	}
	test.Tap(checks["Mac"])
	if !slices.Contains(p.config().Platforms, "Mac") {
		t.Fatal("missing alternative target")
	}
	test.Tap(checks["Custom"])
	if p.config().RemoteTargets["Mac@5.9"] != "next" {
		t.Fatal("unrelated override lost")
	}
	for _, opt := range p.platforms.options {
		if opt.Name != "Mac" {
			continue
		}
		p.editPlatform(opt)
		popup := win.Canvas().Overlays().Top()
		versions := prepareControls[*widget.Select](popup)
		if len(versions) != 1 || !slices.Contains(versions[0].Options, "UE 5.9") {
			t.Fatal("out-of-range overrides are inaccessible")
		}
		versions[0].SetSelected("UE 5.4")
		for _, e := range prepareControls[*widget.Entry](popup) {
			if strings.Contains(e.PlaceHolder, "SSH") {
				e.SetText("mac54")
			}
		}
		versions[0].SetSelected("All versions")
		for _, b := range prepareControls[*widget.Button](popup) {
			if b.Text == "Apply" {
				test.Tap(b)
				break
			}
		}
		got := p.config()
		if got.RemoteTargets["Mac@5.4"] != "mac54" || got.RemoteTargets["Mac"] != "build-mac" || got.RemoteTargets["Mac@5.9"] != "next" || !reflect.DeepEqual(got.SDKPaths, cfg.SDKPaths) || !reflect.DeepEqual(got.RemoteEngineRoots, cfg.RemoteEngineRoots) {
			t.Fatalf("dialog lost profile values: %+v", got)
		}
		got.RemoteTargets["Mac"] = "other"
		if p.config().RemoteTargets["Mac"] != "build-mac" {
			t.Fatal("running profile aliases live settings")
		}
	}
	p.plugin.SetText("other.uplugin")
	if p.platforms.scan == nil || p.reviewed {
		t.Fatal("editor change did not invalidate review and queue a rescan")
	}
	p.clearPassword()
	if p.platforms.scan != nil || p.reviewed {
		t.Fatal("lock did not stop pending scan")
	}
	p.export.SetChecked(false)
	if !p.config().SkipPlugin || !slices.Contains(p.config().Platforms, "Custom") {
		t.Fatal("switching to scripts lost selections")
	}
	project := releaseEntry("demo.uproject", "")
	view, selected := p.jobPlatformView(project, nil)
	if len(prepareControls[*widget.Check](view)) != 2 {
		t.Fatal("Unreal project should offer Windows and Linux only")
	}
	project.SetText("job.ps1")
	for _, check := range prepareControls[*widget.Check](view) {
		if check.Text == "Mac" {
			test.Tap(check)
		}
	}
	if !slices.Equal(*selected, []string{"Mac"}) {
		t.Fatalf("script targets not editable: %v", *selected)
	}
}

func TestPrepareConfirmsExactSSHHostsAndCancelsOnLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GorgeousPublish.json")
	t.Setenv("GORGEOUS_PUBLISH_PROFILE", path)
	c := publishing.Default()
	c.First, c.Last = "5.4", "5.5"
	c.Plugin = "Bridge.uplugin"
	c.EngineRoot = "Engines"
	c.Platforms = []string{"Mac", "IOS"}
	c.RemoteTargets = map[string]string{"Mac": "editor@host-1:2300", "Mac@5.5": "host-2", "IOS": "host-2", "TVOS": "unused"}
	if err := os.WriteFile(filepath.Join(dir, c.Plugin), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishing.Save(path, c); err != nil {
		t.Fatal(err)
	}
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Build")
	defer win.Close()
	p := &preparePanel{win: win}
	win.SetContent(p.view())
	win.Resize(fyne.NewSize(900, 620))
	if !slices.Equal(p.remoteHosts(), []string{"editor@host-1:2300", "host-2"}) || p.build.Text != "Build with SSH" || p.transport.Text != "SSH build" {
		t.Fatalf("remote hosts missing or misidentified: %v", p.remoteHosts())
	}
	// Review is synthetic here so this remains offline even without ssh.exe.
	p.reviewed, p.review = true, []string{"reviewed"}
	p.password.SetText("fixture")
	p.confirm.SetText("fixture")
	test.Tap(p.build)
	top := win.Canvas().Overlays().Top()
	if top == nil || p.busy {
		t.Fatal("remote build skipped the second approval")
	}
	var text string
	for _, l := range prepareControls[*widget.Label](top) {
		text += l.Text
	}
	if !strings.Contains(text, "plugin source") || !strings.Contains(text, "editor@host-1:2300") || !strings.Contains(text, "host-2") || strings.Contains(text, "unused") {
		t.Fatal(text)
	}
	p.clearPassword()
	if p.reviewed || len(p.review) != 0 || !p.build.Disabled() || p.password.Text != "" || p.confirm.Text != "" {
		t.Fatal("lock retained a previous review")
	}
	for _, b := range prepareControls[*widget.Button](top) {
		if b.Text == "Send and build" {
			test.Tap(b)
			break
		}
	}
	if p.busy || p.cancel != nil {
		t.Fatal("stale authorization started the build")
	}
	p.export.SetChecked(false)
	if p.build.Text != "Build locally" || len(p.remoteHosts()) != 0 {
		t.Fatal("script-only operation inherited remote plugin jobs")
	}
}

func TestPreparePartialReadinessAndRemoteReview(t *testing.T) {
	o := publishing.PlatformOption{Name: "Mac", Allowed: true, Checks: []publishing.PlatformCheck{
		{Version: "5.4", Ready: true, Remote: "build-mac"}, {Version: "5.5", Ready: false},
	}}
	if state, ok := platformCount(o); ok || state != "1/2" {
		t.Fatalf("misleading readiness: %s", state)
	}
	p := preparePanel{export: &widget.Check{Checked: true}, platforms: preparePlatforms{selected: []string{"Mac"}, options: []publishing.PlatformOption{o}}}
	if msg := p.platformSummary(); !strings.Contains(msg, "5.5") || !strings.Contains(msg, "build-mac") {
		t.Fatal(msg)
	}
}

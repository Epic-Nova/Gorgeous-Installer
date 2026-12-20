//go:build cgo

package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/publisheraccess"
	"gorgeous-installer/internal/publishing"
)

// Local preparation has no API client or publisher credentials. A loaded
// profile is inert until its exact settings pass preflight and the user builds.
type preparePanel struct {
	matrix                                                                  *fyne.Container
	surface                                                                 *container.ThemeOverride
	onRelease                                                               func(string, string)
	win                                                                     fyne.Window
	profile, name, slug, plugin, engines, output, first, last, sdk, scratch *widget.Entry
	password, confirm                                                       *widget.Entry
	platforms                                                               preparePlatforms
	applying                                                                bool
	review                                                                  []string
	export                                                                  *widget.Check
	credentials, pluginRow, jobs                                            *fyne.Container
	items                                                                   []publishing.Item
	status, transport                                                       *canvas.Text
	log                                                                     *widget.Label
	scroll                                                                  *container.Scroll
	check, build, stop                                                      *widget.Button
	progress                                                                *widget.ProgressBarInfinite
	busy, reviewed                                                          bool
	cancel                                                                  context.CancelFunc
}

func releaseTitle(text string) *canvas.Text {
	t := canvas.NewText(text, gtTextPrimary)
	t.TextSize = 21
	t.TextStyle = fyne.TextStyle{Bold: true}
	return t
}

func releaseSection(title string, body fyne.CanvasObject) fyne.CanvasObject {
	heading := newGTValueLabel(title)
	heading.TextSize = 15
	return newGTRoundedSurface(gtBg1, 12, container.NewPadded(container.NewBorder(
		container.NewPadded(heading), nil, nil, nil, body)))
}

func releaseEntry(value, placeholder string) *widget.Entry {
	e := widget.NewEntry()
	e.SetPlaceHolder(placeholder)
	e.SetText(value)
	return e
}

func releasePath(win fyne.Window, entry *widget.Entry, extensions ...string) fyne.CanvasObject {
	browse := widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() {
		if len(extensions) == 0 {
			dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
				if err != nil {
					dialog.ShowError(err, win)
				} else if uri != nil {
					entry.SetText(normalizeURIPath(uri))
				}
			}, win)
			return
		}
		d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
			if err != nil {
				dialog.ShowError(err, win)
				return
			}
			if r != nil {
				path := normalizeURIPath(r.URI())
				r.Close()
				if entry.MultiLine && strings.TrimSpace(entry.Text) != "" {
					path = strings.TrimSpace(entry.Text) + "\n" + path
				}
				entry.SetText(path)
			}
		}, win)
		d.SetFilter(storage.NewExtensionFileFilter(extensions))
		d.Show()
	})
	browse.Importance = widget.LowImportance
	return container.NewBorder(nil, nil, nil, browse, entry)
}

func (p *preparePanel) view() fyne.CanvasObject {
	p.profile = releaseEntry("GorgeousPublish.json", "Profile path")
	p.name = releaseEntry("", "Release name")
	p.slug = releaseEntry("", "Public folder (optional)")
	p.plugin = releaseEntry("", "Select the .uplugin file")
	p.engines = releaseEntry("", "Parent of UE_5.x")
	p.output = releaseEntry("", "Output directory")
	p.first = releaseEntry("", "5.0")
	p.last = releaseEntry("", "5.9")
	p.sdk = releaseEntry("", "Optional Linux SDK script")
	p.scratch = releaseEntry("", "Optional build directory")
	p.export = widget.NewCheck("Export encrypted plugin ZIPs", nil)
	p.password, p.confirm = widget.NewPasswordEntry(), widget.NewPasswordEntry()
	p.password.SetPlaceHolder("Password")
	p.confirm.SetPlaceHolder("Confirm password")
	p.credentials = container.NewVBox(newGTLabel("Plugin ZIP password  ·  session only"), container.NewGridWithColumns(2, p.password, p.confirm))
	p.jobs = container.NewVBox()

	load := widget.NewButtonWithIcon("Load", theme.FolderOpenIcon(), func() { p.load(p.profile.Text) })
	save := widget.NewButtonWithIcon("Save", theme.DocumentSaveIcon(), p.save)
	profileRow := container.NewBorder(nil, nil, newGTValueLabel("Profile"), container.NewHBox(load, save), releasePath(p.win, p.profile, ".json"))
	p.transport = newGTLabel("Local build")
	header := container.NewVBox(container.NewHBox(releaseTitle("Prepare Plugin for Publishing"), layout.NewSpacer(), p.transport), profileRow)

	versionRange := container.NewGridWithColumns(2,
		container.NewBorder(nil, nil, newGTLabel("From"), nil, p.first),
		container.NewBorder(nil, nil, newGTLabel("To"), nil, p.last))
	p.pluginRow = container.NewBorder(nil, nil, nil, nil, releasePath(p.win, p.plugin, ".uplugin"))
	source := container.New(layout.NewFormLayout(),
		newGTLabel("Name"), container.NewGridWithColumns(2, p.name, container.NewBorder(nil, nil, newGTLabel("Slug"), nil, p.slug)),
		newGTLabel("Engine root"), releasePath(p.win, p.engines),
		newGTLabel("Unreal"), versionRange,
		newGTLabel("Output"), releasePath(p.win, p.output),
		newGTLabel("Plugin"), container.NewVBox(p.export, p.pluginRow))
	addDemo := widget.NewButtonWithIcon("Demo", theme.ContentAddIcon(), func() { p.edit(-1, "demo") })
	addExample := widget.NewButtonWithIcon("Example", theme.ContentAddIcon(), func() { p.edit(-1, "example") })
	add := container.NewGridWithColumns(2, addDemo, addExample)
	advanced := widget.NewAccordion(widget.NewAccordionItem("Build directories and Linux SDK", container.New(layout.NewFormLayout(),
		newGTLabel("Scratch"), releasePath(p.win, p.scratch), newGTLabel("SDK script"), releasePath(p.win, p.sdk, ".ps1", ".sh"))))
	inputs := container.NewVScroll(container.NewVBox(releaseSection("Build targets", source),
		p.platformView(),
		releaseSection("Demos and examples", container.NewVBox(p.jobs, add)), advanced))

	p.status = newGTValueLabel("")
	p.log = releaseText("")
	p.matrix = container.NewVBox()
	p.scroll = container.NewVScroll(container.NewVBox(p.matrix, p.log))
	p.progress = widget.NewProgressBarInfinite()
	p.progress.Stop()
	p.progress.Hide()
	p.check = widget.NewButtonWithIcon("Preflight", theme.SearchIcon(), p.preflight)
	p.check.Importance = widget.HighImportance
	p.build = widget.NewButtonWithIcon("Build locally", theme.MediaPlayIcon(), p.run)
	p.build.Importance = widget.HighImportance
	p.stop = widget.NewButtonWithIcon("Cancel build", theme.MediaStopIcon(), func() {
		if p.cancel != nil {
			p.cancel()
			p.stop.Disable()
			p.message("Cancelling", accentUpdate)
		}
	})
	p.stop.Hide()
	actions := container.NewVBox(p.credentials, p.progress, container.NewGridWithColumns(2, p.check, p.build), p.stop)
	right := releaseSection("Build plan", container.NewBorder(container.NewPadded(p.status), actions, nil, nil, newGTRoundedSurface(gtBg0, 8, p.scroll)))
	columns := container.NewHSplit(inputs, right)
	columns.Offset = .56
	for _, e := range []*widget.Entry{p.name, p.slug, p.output} {
		e.OnChanged = func(string) { p.changed() }
	}
	for _, e := range []*widget.Entry{p.profile, p.plugin, p.engines, p.first, p.last, p.sdk, p.scratch} {
		e.OnChanged = func(string) {
			if p.applying {
				return
			}
			if e == p.first {
				p.renderJobs()
			}
			p.changed()
			p.schedulePlatforms()
		}
		e.OnSubmitted = func(string) { p.rescanPlatforms() }
	}
	p.password.OnChanged = func(string) { p.refreshBuild() }
	p.confirm.OnChanged = p.password.OnChanged
	p.export.OnChanged = func(b bool) {
		if b {
			p.pluginRow.Show()
			p.credentials.Show()
		} else {
			p.pluginRow.Hide()
			p.credentials.Hide()
			p.clearPassword()
		}
		if !p.applying {
			p.rescanPlatforms()
		}
	}
	p.apply(publishing.Default())
	if path := os.Getenv("GORGEOUS_PUBLISH_PROFILE"); strings.EqualFold(filepath.Ext(path), ".json") {
		p.profile.SetText(path)
		p.load(path)
	} else if path := publishing.Discover(); path != "" {
		p.load(path)
	}
	p.surface = publisherSurface(container.NewPadded(container.NewBorder(header, nil, nil, nil, columns)))
	return p.surface
}

func (p *preparePanel) config() publishing.Config {
	return publishing.Config{
		Name: p.name.Text, Slug: p.slug.Text, Plugin: p.plugin.Text, EngineRoot: p.engines.Text,
		First: p.first.Text, Last: p.last.Text, Platforms: slices.Clone(p.platforms.selected),
		SDKPaths: maps.Clone(p.platforms.sdk), RemoteTargets: maps.Clone(p.platforms.hosts), RemoteEngineRoots: maps.Clone(p.platforms.roots),
		Output: p.output.Text, SDKScript: p.sdk.Text, Scratch: p.scratch.Text,
		SkipPlugin: !p.export.Checked, Items: slices.Clone(p.items),
	}
}

func (p *preparePanel) apply(c publishing.Config) {
	p.applying = true
	p.clearPassword()
	p.name.SetText(c.Name)
	p.slug.SetText(c.Slug)
	p.plugin.SetText(c.Plugin)
	p.engines.SetText(c.EngineRoot)
	p.first.SetText(c.First)
	p.last.SetText(c.Last)
	p.output.SetText(c.Output)
	p.sdk.SetText(c.SDKScript)
	p.scratch.SetText(c.Scratch)
	p.export.SetChecked(!c.SkipPlugin)
	p.platforms.selected = platformNames(c.Platforms)
	p.platforms.platformSettings = platformSettings{maps.Clone(c.SDKPaths), maps.Clone(c.RemoteTargets), maps.Clone(c.RemoteEngineRoots)}
	p.items = slices.Clone(c.Items)
	p.renderJobs()
	p.applying = false
	p.rescanPlatforms()
}

func (p *preparePanel) load(file string) {
	p.platforms.stopScan()
	c, err := publishing.Load(file)
	if err != nil {
		p.changed()
		p.message("Could not load profile", accentError)
		p.log.SetText(err.Error())
		return
	}
	p.profile.SetText(file)
	p.apply(c)
	p.linkRelease(file, c)
}

func (p *preparePanel) linkRelease(path string, c publishing.Config) {
	if p.onRelease == nil {
		return
	}
	output := c.Output
	if !filepath.IsAbs(output) {
		output = filepath.Join(filepath.Dir(path), output)
	}
	slug := c.Slug
	if slug == "" {
		slug = strings.ReplaceAll(c.Name, " ", "")
	}
	p.onRelease(filepath.Join(output, "release.json"), slug)
}

func (p *preparePanel) save() {
	path, c := p.profile.Text, p.config()
	write := func() {
		if err := publishing.Save(path, c); err != nil {
			dialog.ShowError(err, p.win)
			return
		}
		dialog.ShowInformation("Profile saved", path, p.win)
	}
	if _, err := os.Stat(path); err == nil {
		dialog.ShowConfirm("Replace profile?", path, func(ok bool) {
			if ok {
				write()
			}
		}, p.win)
	} else {
		write()
	}
}

func (p *preparePanel) message(text string, accent color.Color) {
	p.status.Color = accent
	setCanvasText(p.status, text)
}

func (p *preparePanel) clearPassword() {
	p.platforms.stopScan()
	p.reviewed, p.review = false, nil
	p.password.SetText("")
	p.confirm.SetText("")
	p.refreshBuild()
}

func (p *preparePanel) changed() {
	if p.applying {
		return
	}
	p.reviewed = false
	p.review = nil
	p.refreshBuild()
	if p.busy {
		return
	}
	p.message("Review required", gtTextSecondary)
	p.setBuildTransport()
	p.check.Importance = widget.HighImportance
	p.check.Refresh()
	p.showMatrix()
	p.log.Wrapping = fyne.TextWrapWord
	p.log.SetText(p.platformSummary())
}

func (p *preparePanel) showMatrix() {
	rows := []fyne.CanvasObject{}
	// Keep the familiar side-by-side plan for desktop profiles. Switch to
	// wrapping target lists before extra columns squeeze out the job names.
	selected := p.platforms.selected
	compact := len(selected) > 0 && len(selected) <= 2
	for _, name := range selected {
		if len(name) > 10 {
			compact = false
		}
	}
	add := func(title, method string, enabled bool, targets []string) {
		label := widget.NewLabel(title)
		label.Truncation = fyne.TextTruncateEllipsis
		label.TextStyle = fyne.TextStyle{Bold: true}
		var active []string
		targets = platformNames(targets)
		for _, name := range selected {
			if len(targets) == 0 || slices.Contains(targets, name) {
				active = append(active, name)
			}
		}
		if !enabled || len(active) == 0 {
			label.Importance = widget.LowImportance
		}
		var row fyne.CanvasObject
		if compact {
			columns := container.NewHBox()
			for _, name := range selected {
				cell := newGTLabel(name)
				if method != "" {
					cell.Text = "–"
					if enabled && slices.Contains(active, name) {
						cell.Text, cell.Color = method, releaseAccent
						cell.TextStyle = fyne.TextStyle{Bold: true}
					}
				}
				columns.Add(container.NewGridWrap(fyne.NewSize(78, 34), container.NewCenter(cell)))
			}
			row = container.NewBorder(nil, nil, nil, columns, label)
		} else {
			detail := releaseText(strings.Join(active, "  ·  "))
			format := newGTValueLabel(method)
			format.Color = releaseAccent
			if !enabled || len(active) == 0 {
				format.Color = gtTextSecondary
				detail.SetText("No matching platforms")
				if !enabled {
					detail.SetText("Disabled")
				}
			}
			detail.Importance = widget.LowImportance
			row = container.NewVBox(container.NewBorder(nil, nil, nil, container.NewPadded(format), label), detail)
		}
		if len(rows)%2 == 0 {
			rows = append(rows, newGTRoundedSurface(gtBg1, 6, row))
		} else {
			rows = append(rows, row)
		}
	}
	if compact {
		add("Target", "", true, nil)
	}
	if p.export.Checked {
		add("Plugin  ·  "+p.first.Text+" – "+p.last.Text, "ZIP", true, nil)
	}
	for _, item := range p.items {
		method := map[string]string{".uproject": "UAT", ".ps1": "PS1", ".sh": "Bash"}[strings.ToLower(filepath.Ext(item.Path))]
		if method == "" {
			method = "?"
		}
		add(item.Name, method, !item.Disabled, item.Platforms)
	}
	p.matrix.Objects = rows
	p.matrix.Show()
	p.matrix.Refresh()
	if p.surface != nil {
		p.surface.Refresh()
	}
}

func (p *preparePanel) refreshBuild() {
	if !p.reviewed || p.busy {
		p.build.Disable()
		return
	}
	if p.export.Checked && (p.password.Text == "" || p.password.Text != p.confirm.Text) {
		p.build.Disable()
		if p.confirm.Text == "" {
			p.message("Enter the ZIP password twice", accentUpdate)
		} else {
			p.message("Passwords do not match", accentError)
		}
		return
	}
	if len(p.remoteHosts()) != 0 {
		p.message("Confirm SSH hosts before building", accentUpdate)
	} else {
		p.message("Ready for local build", accentSuccess)
	}
	p.build.Enable()
}

func (p *preparePanel) setBuildTransport() {
	if len(p.remoteHosts()) != 0 {
		p.transport.Color = accentUpdate
		setCanvasText(p.transport, "SSH build")
		p.build.SetText("Build with SSH")
	} else {
		p.transport.Color = gtTextSecondary
		setCanvasText(p.transport, "Local build")
		p.build.SetText("Build locally")
	}
}

func (p *preparePanel) preflight() {
	if p.busy {
		return
	}
	p.rescanPlatforms()
	lines, err := publishing.Plan(p.profile.Text, p.config())
	p.reviewed = err == nil
	if p.reviewed {
		p.review = slices.Clone(lines)
	}
	p.matrix.Hide()
	p.log.Wrapping = fyne.TextWrapWord
	if p.reviewed {
		p.check.Importance = widget.MediumImportance
		p.check.Refresh()
	}
	if err != nil {
		p.message("Check the build targets", accentError)
		lines = append([]string{err.Error(), ""}, lines...)
	}
	p.log.SetText(strings.Join(lines, "\n\n"))
	p.scroll.ScrollToTop()
	p.refreshBuild()
}

func (p *preparePanel) run() {
	p.refreshBuild()
	if p.build.Disabled() {
		return
	}
	if hosts := p.remoteHosts(); len(hosts) > 0 {
		// Approval only covers the exact reviewed plan, while still unlocked.
		approval := slices.Clone(p.review)
		confirm := dialog.NewCustomConfirm("Send plugin source over SSH?", "Send and build", "Cancel", publisherSurface(container.NewBorder(
			releaseText("The build sends the plugin source and content to these SSH hosts. Continue only if you trust each destination."),
			nil, nil, nil, newGTRoundedSurface(gtBg1, 8, container.NewVScroll(releaseText(strings.Join(hosts, "\n")))),
		)), func(ok bool) {
			if ok && p.reviewed && slices.Equal(approval, p.review) && slices.Equal(hosts, p.remoteHosts()) {
				p.runReviewed()
			}
		}, p.win)
		size := p.win.Canvas().Size()
		confirm.Resize(fyne.NewSize(min(560, size.Width-32), min(340, size.Height-32)))
		confirm.Show()
		return
	}
	p.runReviewed()
}

func (p *preparePanel) runReviewed() {
	p.refreshBuild()
	if p.build.Disabled() {
		return
	}
	if !publisheraccess.Ready() {
		p.clearPassword()
		p.message("Publisher access required", accentError)
		return
	}
	path, c := p.profile.Text, p.config()
	if plan, err := publishing.Plan(path, c); err != nil || !slices.Equal(plan, p.review) {
		p.rescanPlatforms()
		p.message("Build targets changed", accentUpdate)
		p.log.SetText("Run preflight again to review the current build targets.")
		return
	}
	password := ""
	if !c.SkipPlugin {
		password = p.password.Text
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel, p.busy, p.reviewed = cancel, true, false
	p.clearPassword()
	p.check.Disable()
	p.check.Hide()
	p.build.Hide()
	p.stop.Enable()
	p.stop.Show()
	p.progress.Show()
	p.progress.Start()
	p.message("Building reviewed targets", gtPrimary)
	p.log.SetText("Building " + c.Name + "…")
	// Keep the running build immutable, even when the next profile is edited.
	go func() {
		defer cancel()
		var mu sync.Mutex
		var lines []string
		queued := false
		log := func(line string) {
			mu.Lock()
			if password != "" {
				line = strings.ReplaceAll(line, password, "••••")
			}
			lines = append(lines, line)
			if len(lines) > 100 {
				lines = lines[len(lines)-100:]
			}
			if queued {
				mu.Unlock()
				return
			}
			queued = true
			mu.Unlock()
			fyne.Do(func() {
				mu.Lock()
				text := strings.Join(lines, "\n")
				queued = false
				mu.Unlock()
				p.log.SetText(text)
				p.scroll.ScrollToBottom()
			})
		}
		err := publishing.Run(ctx, path, c, password, log)
		cancelled := errors.Is(err, context.Canceled) || ctx.Err() != nil
		if err != nil {
			log(fmt.Sprint(err))
		}
		fyne.Do(func() {
			p.cancel, p.busy = nil, false
			p.progress.Stop()
			p.progress.Hide()
			p.stop.Hide()
			p.setBuildTransport()
			p.check.Show()
			p.check.Enable()
			p.build.Show()
			switch {
			case cancelled:
				p.message("Build cancelled", accentUpdate)
			case err != nil:
				p.message("Build failed", accentError)
			default:
				p.message("Local build complete", accentSuccess)
				p.linkRelease(path, c)
			}
		})
	}()
}

func (p *preparePanel) renderJobs() {
	p.jobs.RemoveAll()
	for i, it := range p.items {
		targets := strings.Join(it.Platforms, " + ")
		if targets == "" {
			targets = "All targets"
		}
		engine := it.Engine
		if engine == "" {
			engine = p.first.Text
		}
		line := widget.NewLabel(it.Name)
		line.TextStyle = fyne.TextStyle{Bold: true}
		line.Truncation = fyne.TextTruncateEllipsis
		desc := widget.NewLabel(fmt.Sprintf("%s  ·  UE %s  ·  %s  ·  %s", it.Kind, engine, targets, filepath.Ext(it.Path)))
		desc.Truncation = fyne.TextTruncateEllipsis
		desc.Importance = widget.LowImportance
		enabled := widget.NewCheck("", nil)
		enabled.SetChecked(!it.Disabled)
		enabled.OnChanged = func(b bool) { p.items[i].Disabled = !b; p.changed() }
		edit := widget.NewButtonWithIcon("", theme.DocumentCreateIcon(), func() { p.edit(i, it.Kind) })
		remove := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
			dialog.ShowConfirm("Remove "+it.Kind+"?", it.Name, func(ok bool) {
				if ok {
					p.items = slices.Delete(p.items, i, i+1)
					p.renderJobs()
					p.changed()
				}
			}, p.win)
		})
		edit.Importance = widget.LowImportance
		remove.Importance = widget.LowImportance
		p.jobs.Add(container.NewBorder(nil, nil, enabled, container.NewHBox(edit, remove), container.NewVBox(line, desc)))
	}
}

func (p *preparePanel) edit(index int, kind string) {
	it := publishing.Item{Kind: kind}
	title := "Add " + kind
	if index >= 0 {
		it = p.items[index]
		title = "Edit " + kind
	}
	name := releaseEntry(it.Name, "Display name")
	category := widget.NewSelect([]string{"demo", "example"}, nil)
	category.SetSelected(kind)
	path := releaseEntry(it.Path, ".uproject, .ps1 or .sh")
	engine := releaseEntry(it.Engine, "Defaults to "+p.first.Text)
	targets, selection := p.jobPlatformView(path, it.Platforms)
	args := widget.NewMultiLineEntry()
	args.SetMinRowsVisible(3)
	args.SetPlaceHolder("One argument per line. Spaces are preserved.")
	args.SetText(strings.Join(it.Args, "\n"))
	help := widget.NewLabel("Use {platform}, {output}, {engine}, {version} and {root}.")
	help.Wrapping = fyne.TextWrapWord
	all := releaseText("Leave all clear to follow the build targets. Direct Unreal projects support Windows and Linux.")
	fields := []*widget.FormItem{
		widget.NewFormItem("Type", category),
		widget.NewFormItem("Name", name),
		widget.NewFormItem("Project or script", releasePath(p.win, path, ".uproject", ".ps1", ".sh")),
		widget.NewFormItem("UE version", engine),
		widget.NewFormItem("Platforms", container.NewVBox(targets, all)),
		widget.NewFormItem("Arguments", container.NewVBox(args, help)),
	}
	d := dialog.NewForm(title, "Apply", "Cancel", fields, func(ok bool) {
		if !ok {
			return
		}
		it.Name, it.Kind, it.Path, it.Engine = name.Text, category.Selected, path.Text, engine.Text
		it.Platforms = slices.Clone(*selection)
		it.Args = nil
		if args.Text != "" {
			it.Args = strings.Split(strings.ReplaceAll(args.Text, "\r\n", "\n"), "\n")
		}
		if index < 0 {
			p.items = append(p.items, it)
		} else {
			p.items[index] = it
		}
		p.renderJobs()
		p.changed()
	}, p.win)
	d.Resize(fyne.NewSize(570, 475))
	d.Show()
}

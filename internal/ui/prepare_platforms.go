//go:build cgo

package ui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/publishing"
)

type platformSettings struct {
	sdk, hosts, roots map[string]string
}

type preparePlatforms struct {
	platformSettings
	selected []string
	options  []publishing.PlatformOption
	grid     *fyne.Container
	hint     *widget.Label
	scan     *time.Timer
	epoch    uint64
}

func platformNames(input []string) []string {
	names := slices.Clone(input)
	for i, name := range names {
		// Keep invalid, explicitly selected names visible until removed.
		if normalized := publishing.CanonicalPlatform(name); normalized != "" {
			names[i] = normalized
		}
	}
	return names
}

func togglePlatform(names []string, name string, on bool) []string {
	if !on {
		return slices.DeleteFunc(names, func(s string) bool { return s == name })
	}
	if !slices.Contains(names, name) {
		names = append(names, name)
	}
	return names
}

func (p *preparePanel) platformView() fyne.CanvasObject {
	t := &p.platforms
	t.grid = container.NewGridWithColumns(2)
	t.hint = releaseText("")
	t.hint.Importance = widget.LowImportance
	refresh := widget.NewButtonWithIcon("Rescan", theme.ViewRefreshIcon(), p.rescanPlatforms)
	refresh.Importance = widget.LowImportance
	head := container.NewBorder(nil, nil, nil, refresh, t.hint)
	return releaseSection("Platforms", container.NewVBox(head, t.grid))
}

// Run descriptor and SDK discovery only after a quiet editing interval.
// Locking the publisher, loading another profile or starting preflight
// also invalidates a timer callback already queued on the UI thread.
func (t *preparePlatforms) stopScan() {
	t.epoch++
	if t.scan != nil {
		t.scan.Stop()
		t.scan = nil
	}
}

func (p *preparePanel) schedulePlatforms() {
	t := &p.platforms
	t.stopScan()
	epoch := t.epoch
	t.hint.SetText("Checking platform settings…")
	t.scan = time.AfterFunc(425*time.Millisecond, func() {
		fyne.Do(func() {
			if t.epoch == epoch {
				p.rescanPlatforms()
			}
		})
	})
}

func (p *preparePanel) rescanPlatforms() {
	t := &p.platforms
	t.stopScan()
	c := p.config()
	options, err := publishing.DiscoverPlatforms(p.profile.Text, c)
	if len(options) == 0 {
		for _, name := range []string{"Windows", "Linux"} {
			options = append(options, publishing.PlatformOption{Name: name, Allowed: true})
		}
	}
	for _, name := range t.selected {
		if !slices.ContainsFunc(options, func(o publishing.PlatformOption) bool { return o.Name == name }) {
			options = append(options, publishing.PlatformOption{Name: name, Reason: "This profile target was not discovered. Clear it or check the platform name."})
		}
	}
	t.options = options
	switch {
	case err != nil:
		t.hint.Importance = widget.WarningImportance
		t.hint.SetText(err.Error())
	case c.SkipPlugin:
		t.hint.Importance = widget.LowImportance
		t.hint.SetText("Targets for the selected demos and examples.")
	default:
		t.hint.Importance = widget.LowImportance
		t.hint.SetText("Configured UE versions per platform. Open settings for SDKs and SSH hosts.")
	}
	t.grid.RemoveAll()
	for _, option := range options {
		t.grid.Add(p.platformTile(option))
	}
	p.changed()
}

func platformCount(option publishing.PlatformOption) (string, bool) {
	if !option.Allowed {
		return "Blocked", false
	}
	if len(option.Checks) == 0 {
		return "", true
	}
	ready := 0
	for _, check := range option.Checks {
		if check.Ready {
			ready++
		}
	}
	return fmt.Sprintf("%d/%d", ready, len(option.Checks)), ready == len(option.Checks)
}

func (p *preparePanel) platformTile(option publishing.PlatformOption) fyne.CanvasObject {
	t := &p.platforms
	name := option.Name
	// A stale, denied selection must be removable. Never replace it with a
	// different target or silently drop it during profile loading.
	title := name
	if len([]rune(title)) > 13 {
		title = string([]rune(title)[:12]) + "…"
	}
	check := widget.NewCheck(title, nil)
	check.SetChecked(slices.Contains(t.selected, name))
	if !option.Allowed && !check.Checked {
		check.Disable()
	}
	state, ready := platformCount(option)
	status := newGTLabel(state)
	button := widget.NewButtonWithIcon("", theme.SettingsIcon(), func() { p.editPlatform(option) })
	button.Importance = widget.LowImportance
	if !option.Allowed {
		button.SetIcon(theme.InfoIcon())
	}
	if !p.export.Checked && option.Allowed {
		button.Hide()
	}
	refresh := func() {
		status.Color = gtTextSecondary
		if check.Checked {
			status.Color = releaseAccent
			if !ready {
				status.Color = accentUpdate
			}
		}
		status.Refresh()
	}
	refresh()
	check.OnChanged = func(on bool) {
		t.selected = togglePlatform(t.selected, name, on)
		if !option.Allowed {
			check.Disable()
		}
		refresh()
		p.changed()
	}
	return newGTRoundedSurface(gtBg0, 6, container.NewBorder(nil, nil, nil, container.NewHBox(status, button), check))
}

func (p *preparePanel) remoteHosts() []string {
	if !p.export.Checked {
		return nil
	}
	var hosts []string
	for _, o := range p.platforms.options {
		if !slices.Contains(p.platforms.selected, o.Name) || !o.Allowed {
			continue
		}
		for _, c := range o.Checks {
			if c.Remote != "" && !slices.Contains(hosts, c.Remote) {
				hosts = append(hosts, c.Remote)
			}
		}
	}
	return hosts
}

func (p *preparePanel) platformSummary() string {
	if len(p.platforms.selected) == 0 {
		return "Select at least one platform."
	}
	if !p.export.Checked {
		return "Preflight checks the files and lists the scripts to review before building."
	}
	var lines []string
	for _, o := range p.platforms.options {
		if !slices.Contains(p.platforms.selected, o.Name) {
			continue
		}
		if !o.Allowed {
			lines = append(lines, o.Name+" is blocked. "+o.Reason)
			continue
		}
		var missing []string
		reason := ""
		for _, check := range o.Checks {
			if !check.Ready {
				missing = append(missing, check.Version)
				if len(missing) == 1 {
					reason = check.Detail
				} else if reason != check.Detail {
					reason = ""
				}
			}
		}
		if len(missing) > 0 {
			versions := strings.Join(missing, ", ")
			if len(missing) == len(o.Checks) && len(missing) > 2 {
				versions = missing[0] + " – " + missing[len(missing)-1]
			}
			if reason == "" {
				reason = "Open the platform settings for details."
			}
			lines = append(lines, o.Name+" needs setup for UE "+versions+". "+reason)
		}
	}
	if hosts := p.remoteHosts(); len(hosts) > 0 {
		lines = append([]string{"Remote builds send plugin source to " + strings.Join(hosts, ", ") + "."}, lines...)
	}
	if len(lines) == 0 {
		return "Preflight checks files and lists the scripts to review. Paths are relative to the JSON profile."
	}
	return strings.Join(lines, "\n\n")
}

// Script targets are independent of module restrictions. Project jobs only
// support Windows and Linux. Preserve a conflicting choice for explicit removal.
func (p *preparePanel) jobPlatformView(path *widget.Entry, initial []string) (fyne.CanvasObject, *[]string) {
	selected := platformNames(initial)
	grid := container.NewGridWithColumns(2)
	names := []string{"Windows", "Linux"}
	for _, o := range p.platforms.options {
		names = togglePlatform(names, o.Name, true)
	}
	for _, name := range selected {
		names = togglePlatform(names, name, true)
	}
	draw := func(value string) {
		grid.RemoveAll()
		for _, name := range names {
			allowed := !strings.HasSuffix(strings.ToLower(value), ".uproject") || name == "Windows" || name == "Linux"
			if !allowed && !slices.Contains(selected, name) {
				continue
			}
			check := widget.NewCheck(name, nil)
			check.SetChecked(slices.Contains(selected, name))
			check.OnChanged = func(on bool) {
				selected = togglePlatform(selected, name, on)
				if !allowed {
					check.Disable()
				}
			}
			grid.Add(check)
		}
	}
	draw(path.Text)
	path.OnChanged = draw
	scroll := container.NewVScroll(grid)
	scroll.SetMinSize(fyne.NewSize(190, 90))
	return scroll, &selected
}

// Preserve profile spelling and unrelated overrides when editing a single target.
func settingKey(values map[string]string, name, version string) string {
	for k := range values {
		target, v, _ := strings.Cut(k, "@")
		if v == version && publishing.CanonicalPlatform(target) == name {
			return k
		}
	}
	if version == "" {
		return name
	}
	return name + "@" + version
}

// Collapse identical consecutive results, e.g. one missing Launcher component
// across six engine versions. Keep version-specific failures visible.
func platformChecks(option publishing.PlatformOption) *fyne.Container {
	checks := container.NewVBox()
	if option.Reason != "" {
		checks.Add(releaseText(option.Reason))
	}
	for i := 0; i < len(option.Checks); {
		check := option.Checks[i]
		j := i + 1
		for ; j < len(option.Checks); j++ {
			next := option.Checks[j]
			if check.Ready != next.Ready || check.Detail != next.Detail || check.Remote != next.Remote {
				break
			}
		}
		version := "UE " + check.Version
		if j > i+1 {
			version += " – " + option.Checks[j-1].Version
		}
		state := newGTValueLabel("Ready")
		state.Color = accentSuccess
		if !check.Ready {
			state.Text, state.Color = "Needs setup", accentUpdate
		} else if check.Remote != "" {
			state.Text, state.Color = "SSH configured", releaseAccent
		}
		row := container.NewVBox(container.NewBorder(nil, nil, newGTValueLabel(version), state), releaseText(check.Detail))
		checks.Add(newGTRoundedSurface(gtBg1, 8, container.NewPadded(row)))
		i = j
	}
	return checks
}

func (p *preparePanel) editPlatform(option publishing.PlatformOption) {
	name := option.Name
	if !option.Allowed {
		dialog.ShowInformation(name+" is blocked", option.Reason, p.win)
		return
	}
	t := &p.platforms
	draft := platformSettings{maps.Clone(t.sdk), maps.Clone(t.hosts), maps.Clone(t.roots)}
	sdk := releaseEntry("", "Automatic")
	host := releaseEntry("", "SSH alias or user@hostname")
	root := releaseEntry("", "Remote parent folder of UE_5.x")
	fields := []struct {
		values *map[string]string
		entry  *widget.Entry
	}{
		{&draft.sdk, sdk}, {&draft.hosts, host}, {&draft.roots, root},
	}
	versions := []string{"All versions"}
	for _, check := range option.Checks {
		versions = append(versions, "UE "+check.Version)
	}
	// Keep overrides for engines outside the visible range editable.
	for _, field := range fields {
		var extra []string
		for k := range *field.values {
			target, v, ok := strings.Cut(k, "@")
			if ok && publishing.CanonicalPlatform(target) == name && !slices.Contains(versions, "UE "+v) {
				extra = append(extra, "UE "+v)
			}
		}
		slices.Sort(extra)
		versions = append(versions, extra...)
	}
	version := ""
	flush := func() {
		for _, field := range fields {
			k := settingKey(*field.values, name, version)
			if field.entry.Text == (*field.values)[k] {
				continue
			}
			value := strings.TrimSpace(field.entry.Text)
			if value == "" {
				delete(*field.values, k)
			} else {
				if *field.values == nil {
					*field.values = make(map[string]string)
				}
				(*field.values)[k] = value
			}
		}
	}
	load := func() {
		for _, field := range fields {
			values := *field.values
			field.entry.SetText(values[settingKey(values, name, version)])
		}
		if name == "Windows" {
			// A stale remote binding from another version must still be removable.
			for _, e := range []*widget.Entry{host, root} {
				e.SetPlaceHolder("Local builds only")
				if e.Text == "" {
					e.Disable()
				} else {
					e.Enable()
				}
			}
		}
	}
	scope := widget.NewSelect(versions, nil)
	scope.SetSelected(versions[0])
	load()
	scope.OnChanged = func(next string) {
		flush()
		version = ""
		if next != versions[0] {
			version = strings.TrimPrefix(next, "UE ")
		}
		load()
	}
	form := container.New(layout.NewFormLayout(),
		newGTLabel("Apply to"), scope,
		newGTLabel("Local SDK"), releasePath(p.win, sdk),
		newGTLabel("SSH host"), host,
		newGTLabel("Engine root"), root)
	info := releaseText("Set a local SDK or an SSH host. Empty fields inherit defaults. Preflight stays local. Only a remote build sends plugin source to the host.")
	if name == "Windows" {
		info.SetText("Windows requires a local build. Leave the SDK blank for automatic detection.")
	}
	checks := platformChecks(option)
	summary := container.NewVScroll(checks)
	summary.SetMinSize(fyne.NewSize(220, 100))
	body := container.NewBorder(nil, container.NewVBox(form, info), nil, nil, summary)
	d := dialog.NewCustomConfirm(name+" build settings", "Apply", "Cancel", publisherSurface(body), func(ok bool) {
		if !ok {
			return
		}
		flush()
		t.platformSettings = draft
		p.rescanPlatforms()
	}, p.win)
	size := p.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(660, size.Width-32), min(540, 365+float32(len(checks.Objects))*90, size.Height-32)))
	d.Show()
}

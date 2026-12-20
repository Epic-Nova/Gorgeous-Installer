//go:build cgo

package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
)

type releaseBrowser struct {
	app         *GUIApp
	win         fyne.Window
	log         func(string, ...any)
	edit        func(api.StoredRelease, bool)
	build       func(api.SystemItem)
	profileSlug string

	inventory                             api.ReleaseInventory
	systems                               []api.SystemItem
	rows                                  []releaseEntryView
	selected, source                      string
	loaded, serviceLoaded, busy, fetching bool
	warning, serviceError                 string
	busyText                              string

	search                                *widget.Entry
	surface                               *container.ThemeOverride
	kind, order                           *widget.Select
	refresh                               *widget.Button
	filters                               map[string]*widget.Button
	list                                  *widget.List
	inspector                             *fyne.Container
	empty                                 *fyne.Container
	status                                *widget.Label
	selectFiles, selectAll, registerBatch *widget.Button
	batchBar                              *fyne.Container
	batchSummary                          *widget.Label
	marked                                map[string]bool
}

func browserLine(value string, bold bool) *widget.Label {
	l := widget.NewLabel(value)
	l.Truncation = fyne.TextTruncateEllipsis
	l.TextStyle = fyne.TextStyle{Bold: bold}
	if !bold {
		l.SizeName = theme.SizeNameCaptionText
		l.Importance = widget.LowImportance
	}
	return l
}

func (b *releaseBrowser) view() fyne.CanvasObject {
	b.source = allReleases
	b.search = widget.NewEntry()
	b.search.SetPlaceHolder("Search files, versions, plugins or SHA-256")
	clear := widget.NewButtonWithIcon("", theme.CancelIcon(), func() { b.search.SetText("") })
	clear.Importance = widget.LowImportance
	b.search.ActionItem = clear
	b.kind = widget.NewSelect([]string{allTypes, "Plugins", "Examples", "Demos", "Systems", "Integrations", "Installer"}, nil)
	b.kind.SetSelectedIndex(0)
	b.order = widget.NewSelect([]string{"Name", "Latest", "Largest"}, nil)
	b.order.SetSelectedIndex(0)
	b.refresh = widget.NewButtonWithIcon("Load inventory", theme.LoginIcon(), b.load)
	b.status = browserLine("", false)
	b.status.Alignment = fyne.TextAlignTrailing
	b.filters = map[string]*widget.Button{}
	sources := container.NewHBox()
	for _, source := range []string{allReleases, registrySource, storageSource, serviceSource} {
		button := widget.NewButton(source, func() {
			if source != storageSource {
				b.marked = nil
			}
			b.source = source
			b.render()
			if source == serviceSource && !b.serviceLoaded {
				b.loadSystems()
			}
		})
		b.filters[source] = button
		sources.Add(button)
	}
	b.list = widget.NewList(func() int { return len(b.rows) }, func() fyne.CanvasObject { return newBrowserRow() }, func(i int, o fyne.CanvasObject) {
		if i >= 0 && i < len(b.rows) {
			o.(*browserRow).bind(b, i)
		}
	})
	b.list.OnSelected = func(i int) {
		if i < 0 || i >= len(b.rows) {
			return
		}
		r := b.rows[i]
		b.selected = r.id()
		b.details(r)
	}
	b.empty = container.NewStack()
	b.inspector = container.NewStack()
	b.search.OnChanged = func(string) { b.render() }
	b.kind.OnChanged = b.search.OnChanged
	b.order.OnChanged = b.search.OnChanged
	toolbar := container.NewBorder(nil, nil, nil, container.NewHBox(b.kind, b.order, b.refresh), b.search)
	b.setupBatch()
	header := container.NewVBox(toolbar, container.NewBorder(nil, nil, sources, b.selectFiles, b.status))
	center := container.NewStack(b.list, b.empty)
	split := container.NewHSplit(newGTRoundedSurface(gtBg0, 8, center), newGTRoundedSurface(gtBg2, 8, container.NewPadded(b.inspector)))
	split.Offset = .62
	b.surface = publisherSurface(container.NewPadded(container.NewBorder(header, b.batchBar, nil, nil, split)))
	b.render()
	return b.surface
}

func (b *releaseBrowser) message() string {
	switch {
	case b.busy:
		return b.busyText
	case b.warning != "":
		return b.warning
	case b.inventory.StorageUnavailable:
		return "S3 listing unavailable"
	case b.inventory.Truncated:
		return "Partial inventory · limit reached"
	case b.fetching:
		return "Reading update service…"
	case b.serviceError != "":
		return b.serviceError
	case !b.loaded && b.source != serviceSource:
		return "Inventory locked"
	}
	if len(b.rows) == 1 {
		return "1 result"
	}
	return fmt.Sprintf("%d results", len(b.rows))
}

func (b *releaseBrowser) render() {
	defer b.surface.Refresh()
	b.list.UnselectAll()
	b.rows = nil
	counts := map[string]int{}
	for _, r := range releaseEntries(b.inventory, b.systems) {
		if !r.matches(allReleases, b.kind.Selected, b.search.Text) {
			continue
		}
		counts[allReleases]++
		counts[r.source]++
		if b.source == allReleases || b.source == r.source {
			b.rows = append(b.rows, r)
		}
	}
	sortReleaseEntries(b.rows, b.order.Selected)
	b.batchControls(counts[storageSource])
	for source, button := range b.filters {
		label := source
		if source == storageSource && b.inventory.Truncated {
			label = "Public"
		}
		if (b.loaded && source != serviceSource) || (source == serviceSource && b.serviceLoaded) {
			if source != storageSource || !b.inventory.StorageUnavailable {
				label += fmt.Sprintf("  %d", counts[source])
			}
		}
		button.Importance = widget.LowImportance
		if b.source == source {
			button.Importance = widget.MediumImportance
		}
		button.SetText(label)
		button.Refresh()
	}
	b.status.Importance = widget.LowImportance
	if b.warning != "" || b.serviceError != "" || b.inventory.Truncated || b.inventory.StorageUnavailable {
		b.status.Importance = widget.WarningImportance
	}
	b.status.SetText(b.message())
	b.status.Refresh()
	b.refresh.Importance = widget.HighImportance
	if b.source == serviceSource || b.loaded {
		b.refresh.SetText("Refresh")
		b.refresh.SetIcon(theme.ViewRefreshIcon())
		b.refresh.Importance = widget.MediumImportance
	} else {
		b.refresh.SetText("Load inventory")
		b.refresh.SetIcon(theme.LoginIcon())
	}
	if b.busy || (b.source == serviceSource && b.fetching) {
		b.refresh.Disable()
	} else {
		b.refresh.Enable()
	}
	b.refresh.Refresh()
	b.list.Refresh()
	if len(b.rows) == 0 {
		b.selected = ""
		b.list.Hide()
		b.showEmpty()
		return
	}
	b.empty.Hide()
	b.list.Show()
	i := slices.IndexFunc(b.rows, func(r releaseEntryView) bool { return r.id() == b.selected })
	if i < 0 {
		i = 0
	}
	b.list.Select(i)
}

func (b *releaseBrowser) showEmpty() {
	heading := "No matching files"
	description := "Clear the filters or choose a different source."
	side := "File details"
	summary := "Select a release to inspect its version, destination and checksum."
	icon := theme.SearchIcon()
	switch {
	case !b.loaded && b.source != serviceSource:
		heading = "Browse your releases"
		description = "Use Load inventory to open registered versions and public files with your YubiKey."
		side = "Publisher access"
		summary = "One signature loads the inventory. You can then search, inspect and copy paths without signing again."
		icon = theme.FolderOpenIcon()
	case b.source == serviceSource && b.fetching:
		heading = "Reading update service"
		description = "Retrieving published versions."
	case b.source == serviceSource && b.serviceError != "":
		heading = "Update service unavailable"
		description = "Refresh to try again."
	case b.source == storageSource && b.inventory.StorageUnavailable:
		heading = "Storage unavailable"
		description = "Refresh to retry the S3 listing."
	case b.kind.Selected == allTypes && strings.TrimSpace(b.search.Text) == "":
		heading = "No releases here yet"
		description = "Uploaded files appear under S3 only until they are registered."
		if b.source == serviceSource {
			heading = "No published updates"
			description = "Use Updates to publish a system, plugin or installer build."
		}
	}
	lead := widget.NewLabelWithStyle(heading, fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	lead.Wrapping = fyne.TextWrapWord
	lead.SizeName = theme.SizeNameHeadingText
	hint := releaseText(description)
	hint.Alignment = fyne.TextAlignCenter
	hint.Importance = widget.LowImportance
	empty := container.NewVBox(container.NewCenter(container.NewGridWrap(fyne.NewSize(42, 42), widget.NewIcon(icon))), lead, hint)
	b.empty.Objects = []fyne.CanvasObject{container.NewPadded(container.NewCenter(container.NewGridWrap(fyne.NewSize(288, 196), empty)))}
	b.empty.Show()
	b.empty.Refresh()
	intro := container.NewVBox(newGTValueLabel(side), widget.NewSeparator(), releaseText(summary))
	if b.profileSlug != "" {
		intro.Add(newGTLabel("Prepared plugin"))
		profile := browserLine(b.profileSlug, true)
		intro.Add(profile)
		intro.Add(widget.NewButtonWithIcon("Filter to plugin", theme.SearchIcon(), func() {
			b.source = allReleases
			b.kind.SetSelectedIndex(0)
			b.search.SetText(b.profileSlug)
			b.render()
		}))
	}
	b.inspector.Objects = []fyne.CanvasObject{container.NewVScroll(container.NewPadded(intro))}
	b.inspector.Refresh()
}

type browserRow struct {
	widget.BaseWidget
	name, meta *widget.Label
	metric     *canvas.Text
	icon       *widget.Icon
	check      *widget.Check
	more       *widget.Button
	menu       func(fyne.Position)
}

func newBrowserRow() *browserRow {
	row := &browserRow{name: browserLine("", true), meta: browserLine("", false),
		icon: widget.NewIcon(theme.FileIcon()), metric: newGTLabel(""),
		more: widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), nil)}
	row.ExtendBaseWidget(row)
	row.check = widget.NewCheck("", nil)
	row.check.Hide()
	row.more.Importance = widget.LowImportance
	row.more.OnTapped = func() {
		pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(row.more)
		row.menu(pos.Add(fyne.NewPos(0, row.more.Size().Height)))
	}
	return row
}

func (r *browserRow) CreateRenderer() fyne.WidgetRenderer {
	file := container.NewCenter(container.NewStack(container.NewPadded(r.icon), r.check))
	r.metric.Alignment = fyne.TextAlignTrailing
	size := container.NewCenter(container.NewGridWrap(fyne.NewSize(82, 20), r.metric))
	labels := container.New(layout.NewCustomPaddedVBoxLayout(-9), r.name, r.meta)
	return widget.NewSimpleRenderer(container.NewBorder(nil, nil, file, container.NewHBox(size, r.more), labels))
}

func (r *browserRow) TappedSecondary(e *fyne.PointEvent) { r.menu(e.AbsolutePosition) }

func (r *browserRow) bind(b *releaseBrowser, i int) {
	item := b.rows[i]
	r.check.OnChanged = nil
	if b.marked != nil && item.source == storageSource && !b.uncertain(item) {
		r.icon.Hide()
		r.check.Show()
		r.check.SetChecked(b.marked[item.file.Key])
		if b.busy {
			r.check.Disable()
		} else {
			r.check.Enable()
		}
		r.check.OnChanged = func(checked bool) {
			if b.marked == nil {
				return
			}
			if checked {
				b.marked[item.file.Key] = true
			} else {
				delete(b.marked, item.file.Key)
			}
			b.selectionCount()
		}
	} else {
		r.check.Hide()
		r.icon.Show()
	}
	r.name.SetText(item.file.Name)
	meta := []string{releaseKindLabel(item.record.Kind)}
	if item.source == storageSource {
		meta = append(meta, "S3")
	}
	if item.record.Version != "" {
		meta = append(meta, item.record.Version)
	}
	if item.record.PackID != "" {
		meta = append(meta, item.record.PackID)
	}
	meta = append(meta, item.record.Plugin)
	r.meta.SetText(strings.Join(meta, "  ·  "))
	icon := theme.FileIcon()
	switch item.group() {
	case "Plugins":
		icon = theme.ComputerIcon()
	case "Examples":
		icon = theme.GridIcon()
	case "Demos":
		icon = theme.MediaPlayIcon()
	case "Systems":
		icon = theme.StorageIcon()
	case "Integrations":
		icon = theme.FolderIcon()
	case "Installer":
		icon = theme.FileApplicationIcon()
	}
	r.icon.SetResource(icon)
	metric := item.size()
	r.metric.Color = gtTextSecondary
	if item.record.Current {
		metric = "Current"
		r.metric.Color = releaseAccent
	} else if item.service != nil {
		metric = "Update"
	}
	setCanvasText(r.metric, metric)
	r.metric.Refresh()
	r.menu = func(pos fyne.Position) {
		if i >= len(b.rows) || b.rows[i].id() != item.id() {
			return
		}
		b.list.Select(i)
		widget.ShowPopUpMenuAtPosition(b.menu(item), b.win.Canvas(), pos)
	}
}

func (b *releaseBrowser) details(r releaseEntryView) {
	title := releaseText(r.file.Name)
	title.Wrapping = fyne.TextWrapBreak
	title.TextStyle = fyne.TextStyle{Bold: true}
	source := r.source
	if b.uncertain(r) {
		source = "Public"
	}
	tag := newGTValueLabel(source + "  /  " + releaseKindLabel(r.record.Kind))
	tag.Color = releaseAccent
	body := container.NewVBox(tag, title, widget.NewSeparator())
	add := func(label, value string, copyable bool) {
		if value == "" {
			return
		}
		text := releaseText(value)
		text.Wrapping = fyne.TextWrapWord
		var button fyne.CanvasObject
		if copyable {
			c := widget.NewButtonWithIcon("", theme.ContentCopyIcon(), func() { b.copyText(value) })
			c.Importance = widget.LowImportance
			button = c
		}
		key := newGTLabel(label)
		if !copyable && label != "Description" {
			body.Add(container.NewBorder(nil, nil, container.NewCenter(container.NewGridWrap(fyne.NewSize(92, 20), key)), nil, text))
			return
		}
		if copyable {
			text.Wrapping = fyne.TextWrapBreak
			text.SizeName = theme.SizeNameCaptionText
			text.TextStyle = fyne.TextStyle{Monospace: true}
		}
		body.Add(container.NewBorder(nil, nil, nil, button, container.New(layout.NewCustomPaddedVBoxLayout(-2), key, text)))
	}
	add("Plugin / ID", r.record.Plugin, false)
	add("Pack", r.record.PackID, false)
	version := r.record.Version
	if r.record.Current {
		version += "  ·  Current"
	}
	add("Version", version, false)
	if r.service != nil {
		add("Target plugin", r.service.TargetPluginName, false)
		add("Minimum Core", r.service.MinimumCoreVersion, false)
		add("Description", r.service.Description, false)
	} else {
		add("Size", fmt.Sprintf("%s  ·  %d B", r.size(), r.file.Size), false)
		if stamp, err := time.Parse(time.RFC3339, r.modified); err == nil {
			add("Last uploaded", stamp.Local().Format("02 Jan 2006  ·  15:04 MST"), false)
		}
		add("Storage key", r.file.Key, true)
		add("Checksum file", r.companion.Key, true)
		if len(r.record.Artifacts) > 1 && r.source == registrySource {
			add("Registration", fmt.Sprintf("%d files in this version", len(r.record.Artifacts)), false)
		}
	}
	add("SHA-256", r.file.SHA256, true)
	if b.marked != nil {
		b.inspector.Objects = []fyne.CanvasObject{container.NewVScroll(container.NewPadded(body))}
		b.inspector.Refresh()
		return
	}
	var more *widget.Button
	more = widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), func() {
		widget.ShowPopUpMenuAtRelativePosition(b.menu(r), b.win.Canvas(), fyne.NewPos(0, more.Size().Height), more)
	})
	label, action := b.primary(r)
	update := widget.NewButtonWithIcon(label, theme.UploadIcon(), action)
	update.Importance = widget.HighImportance
	if b.busy || b.uncertain(r) {
		update.Disable()
	}
	actions := container.NewBorder(nil, nil, nil, more, update)
	b.inspector.Objects = []fyne.CanvasObject{publisherSurface(container.NewBorder(nil, actions, nil, nil, container.NewVScroll(container.NewPadded(body))))}
	b.inspector.Refresh()
}

func (b *releaseBrowser) uncertain(r releaseEntryView) bool {
	return r.source == storageSource && b.inventory.Truncated
}

func (b *releaseBrowser) primary(r releaseEntryView) (string, func()) {
	if b.uncertain(r) {
		return "Registration unknown", func() {}
	}
	if r.service != nil {
		return "Build update…", func() {
			if !b.busy {
				b.build(*r.service)
			}
		}
	}
	if r.source == storageSource {
		if b.inventory.InventoryToken != "" {
			return "Register from S3…", func() { b.registerStored([]releaseEntryView{r}) }
		}
		return "Register files…", func() {
			if !b.busy {
				b.edit(r.record, false)
			}
		}
	}
	return "Update release…", func() {
		if !b.busy {
			b.edit(r.record, true)
		}
	}
}

func (b *releaseBrowser) copyText(text string) {
	b.win.Clipboard().SetContent(text)
	b.status.SetText("Copied to clipboard")
}

func (b *releaseBrowser) menu(r releaseEntryView) *fyne.Menu {
	var items []*fyne.MenuItem
	add := func(label string, icon fyne.Resource, action func()) {
		item := fyne.NewMenuItem(label, action)
		item.Icon = icon
		items = append(items, item)
	}
	label, action := b.primary(r)
	if !b.uncertain(r) && b.marked == nil {
		add(label, theme.UploadIcon(), action)
	}
	if r.service != nil {
		if r.record.Version == r.service.LatestMetadataVersion() {
			add("Edit details…", theme.DocumentCreateIcon(), func() { b.app.showEditDialog(*r.service, b.win, b.loadSystems, b.log) })
		}
	} else if r.source == storageSource {
		if !b.uncertain(r) && b.marked == nil {
			if b.inventory.InventoryToken != "" {
				add("Register from local files…", theme.DocumentIcon(), func() { b.edit(r.record, false) })
			}
			add("Upload and register…", theme.DocumentCreateIcon(), func() { b.edit(r.record, true) })
		}
	} else {
		add("Register existing files…", theme.DocumentIcon(), func() { b.edit(r.record, false) })
	}
	if !r.record.Current && r.record.Version != "" {
		add("Make current…", theme.ConfirmIcon(), func() { b.confirm(r, "promote") })
	}
	if len(items) > 0 {
		items = append(items, fyne.NewMenuItemSeparator())
	}
	add("Find related releases", theme.SearchIcon(), func() {
		if b.marked == nil {
			b.source = allReleases
		}
		b.kind.SetSelectedIndex(0)
		b.search.SetText(r.record.Plugin)
		b.render()
	})
	for _, field := range []struct{ label, value string }{
		{"Copy storage key", r.file.Key}, {"Copy checksum key", r.companion.Key},
		{"Copy SHA-256", r.file.SHA256}, {"Copy version", r.record.Version},
	} {
		if field.value != "" {
			add(field.label, theme.ContentCopyIcon(), func() { b.copyText(field.value) })
		}
	}
	if r.source != storageSource {
		items = append(items, fyne.NewMenuItemSeparator())
		if r.service != nil {
			add("Delete system or version…", theme.DeleteIcon(), func() {
				s := *r.service
				s.Versions = slices.Clone(s.Versions)
				if i := slices.IndexFunc(s.Versions, func(v api.SystemVersionItem) bool { return v.Version == r.record.Version }); i > 0 {
					s.Versions[0], s.Versions[i] = s.Versions[i], s.Versions[0]
				}
				b.app.showDeleteDialog(s, b.win, b.loadSystems, b.log)
			})
		} else {
			add("Remove registration…", theme.DeleteIcon(), func() { b.confirm(r, "delete") })
		}
	}
	for _, item := range items {
		item.Disabled = b.busy
	}
	return fyne.NewMenu("", items...)
}

// The catalog is already readable through the update service. Loading the
// publisher inventory, including private streams, always needs an explicit tap.
func (b *releaseBrowser) open() {
	b.loadSystems()
	b.render()
}

func (b *releaseBrowser) clear() {
	b.marked = nil
	b.inventory = api.ReleaseInventory{}
	b.systems = nil
	b.loaded, b.serviceLoaded, b.busy, b.fetching = false, false, false, false
	b.serviceError, b.warning, b.selected = "", "", ""
	b.source = allReleases
	b.search.SetText("")
	b.kind.SetSelectedIndex(0)
	b.render()
}

func (b *releaseBrowser) loadSystems() {
	ctx := b.app.publisherContext
	if b.fetching || ctx == nil || ctx.Err() != nil {
		return
	}
	b.fetching = true
	b.serviceError = ""
	b.render()
	go func() {
		systems, err := api.GetAllSystems()
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			b.fetching = false
			if err != nil {
				b.serviceError = "Update service unavailable"
			} else {
				b.systems = systems
				b.serviceLoaded = true
			}
			b.render()
		})
	}()
}

func (b *releaseBrowser) signed(work func(context.Context, func(string) (string, error)) (func(), error)) {
	b.request("Waiting for signed access…", work)
}

func (b *releaseBrowser) request(message string, work func(context.Context, func(string) (string, error)) (func(), error)) {
	ctx := b.app.publisherContext
	if b.app.stopDelivery != nil {
		dialog.ShowInformation("Request in progress", "Wait for the current publisher request to finish.", b.win)
		return
	}
	if b.busy || ctx == nil || ctx.Err() != nil {
		return
	}
	b.busy = true
	b.busyText = message
	b.warning = ""
	b.render()
	go func() {
		sign := func(challenge string) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return b.app.performPIVSign(b.win, challenge, b.log, nil)
		}
		apply, err := work(ctx, sign)
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			b.busy = false
			if err != nil {
				b.warning = "Request failed"
				dialog.ShowError(err, b.win)
			} else {
				apply()
			}
			b.render()
		})
	}()
}

func (b *releaseBrowser) load() {
	if b.source == serviceSource || b.source == allReleases {
		b.loadSystems()
	}
	if b.source == serviceSource {
		return
	}
	b.signed(func(ctx context.Context, sign func(string) (string, error)) (func(), error) {
		next, err := api.BrowseReleases(ctx, sign)
		return func() { b.acceptInventory(next) }, err
	})
}

func (b *releaseBrowser) confirm(r releaseEntryView, operation string) {
	if b.busy {
		return
	}
	target := api.ReleaseAction{Action: operation, Scope: r.record.Scope, Plugin: r.record.Plugin, Kind: r.record.Kind, PackID: r.record.PackID, Version: r.record.Version}
	caption := "Make this version current?"
	body := targetCaption(target)
	if operation == "delete" {
		caption = "Remove this registration?"
		body += fmt.Sprintf("\n\nAll %d files in this version will be unregistered.\nThe stored objects will be kept.", len(r.record.Artifacts))
	}
	dialog.ShowConfirm(caption, body, func(ok bool) {
		if !ok || b.selected != r.id() {
			return
		}
		b.signed(func(ctx context.Context, sign func(string) (string, error)) (func(), error) {
			if r.service != nil {
				challenge, err := api.GetPublishChallenge(r.service.SystemId)
				if err != nil {
					return nil, err
				}
				signature, err := sign(challenge)
				if err != nil {
					return nil, err
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return b.loadSystems, api.PromoteSystemVersion(r.service.SystemId, r.record.Version, signature)
			}
			if len(target.Version) == 81 {
				target.Version = strings.TrimPrefix(target.Version, "v")
			}
			versions, err := api.ManageRelease(ctx, target, sign)
			return func() { b.replaceStream(target, versions) }, err
		})
	}, b.win)
}

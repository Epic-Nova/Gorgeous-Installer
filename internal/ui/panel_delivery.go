//go:build cgo

package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publishing"
)

type deliveryInput struct {
	mode, path, plugin, version, pack string
}

type deliveryPlan struct {
	register    *api.ReleaseAction
	uploadFirst bool
	upload      api.ReleaseUpload
	keys        []string
	bytes       int64
}

// For an update, registration is a separate signed operation that can fail
// after delivery. Report that case so a retry never overwrites files silently.
func (d *deliveryPlan) execute(ctx context.Context, send, register func() error) (uploaded bool, err error) {
	if d.register == nil || d.uploadFirst {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := send(); err != nil {
			return false, err
		}
		uploaded = true
	}
	if d.register != nil {
		if err := ctx.Err(); err != nil {
			return uploaded, err
		}
		return uploaded, register()
	}
	return uploaded, nil
}

// The preview and upload share one immutable batch, including the hashes and
// exact remote names. No network request or token is needed to review it.
func planDelivery(request deliveryInput) (*deliveryPlan, error) {
	return planReleaseFiles(request, false)
}

func planReleaseFiles(request deliveryInput, register bool) (*deliveryPlan, error) {
	action := request.action("register")
	if strings.TrimSpace(request.path) == "" {
		return nil, errors.New("select a release manifest or file")
	}
	var files []api.UploadArtifact
	if request.mode == deliveryInventory || strings.EqualFold(filepath.Ext(request.path), ".json") {
		if request.mode != deliveryInventory && action.Scope != "public-demo" {
			return nil, errors.New("select a file for a private release")
		}
		path, err := filepath.Abs(request.path)
		if err != nil {
			return nil, err
		}
		r, err := publishing.LoadRelease(path)
		if err != nil {
			return nil, err
		}
		if request.mode != deliveryInventory && request.plugin != "" && !strings.EqualFold(request.plugin, r.Slug) {
			return nil, errors.New("plugin must match the release manifest")
		}
		action.Scope, action.Plugin = "public-demo", r.Slug
		if request.mode == deliveryInventory {
			action.Kind = ""
		}
		for _, a := range r.Artifacts {
			kind := a.PublicKind(action.Kind)
			if action.Kind != "" && action.Kind != kind {
				continue
			}
			files = append(files, api.UploadArtifact{
				Name: filepath.Base(a.Path), Path: filepath.Join(filepath.Dir(path), a.Path), Size: a.Size, SHA256: a.SHA256, Kind: kind,
			})
		}
		if len(files) == 0 {
			return nil, errors.New("the manifest does not contain this type of release")
		}
	} else {
		if action.Scope == "" {
			return nil, errors.New("select a release type")
		}
		for _, path := range strings.Split(request.path, "\n") {
			path = strings.TrimSpace(path)
			if path == "" {
				continue
			}
			items, err := api.NewUploadArtifacts(path)
			if err != nil {
				return nil, err
			}
			files = append(files, items...)
		}
	}
	action.Artifacts = files
	if err := api.CheckReleaseFiles(action); err != nil {
		return nil, err
	}
	in := action.Upload()
	if !register && request.mode != deliveryInventory {
		identity := action
		identity.Action, identity.Version, identity.Artifacts = "list", "", nil
		if err := api.ValidateReleaseAction(identity); err != nil {
			return nil, err
		}
	}
	if len(in.Artifacts) == 0 || len(in.Artifacts) > 64 {
		return nil, errors.New("select between 1 and 64 files")
	}
	plan := &deliveryPlan{upload: in}
	if register {
		if err := api.ValidateReleaseAction(action); err != nil {
			return nil, err
		}
		plan.register = &action
	}
	for _, file := range in.Artifacts {
		key, err := api.ReleaseUploadKey(in, file.Name)
		if err != nil {
			return nil, err
		}
		plan.keys = append(plan.keys, key)
		plan.bytes += file.Size
	}
	return plan, nil
}

func releaseText(value string) *widget.Label {
	l := widget.NewLabel(value)
	l.Wrapping = fyne.TextWrapWord
	l.Selectable = true
	return l
}

func (d *deliveryPlan) summary() string {
	access := "Private"
	if d.upload.Scope == "public-demo" {
		access = "Public"
	}
	return fmt.Sprintf("%s  ·  %d files  ·  %.2f MiB", access, len(d.keys), float64(d.bytes)/(1<<20))
}

func (d *deliveryPlan) preview() fyne.CanvasObject {
	list := container.NewVBox()
	for i, key := range d.keys {
		file := d.upload.Artifacts[i]
		label := releaseText(key)
		label.Wrapping = fyne.TextWrapBreak
		label.TextStyle = fyne.TextStyle{Bold: true}
		details := releaseText(fmt.Sprintf("%s\n%d bytes  ·  SHA-256\n%s", file.Path, file.Size, file.SHA256))
		details.Importance = widget.LowImportance
		details.SizeName = theme.SizeNameCaptionText
		details.Wrapping = fyne.TextWrapBreak
		list.Add(newGTRoundedSurface(gtBg0, 8, container.NewVBox(label, details)))
	}
	return list
}

func (g *GUIApp) buildDeliveryPanel(win fyne.Window, appendStatus func(string, ...any), register bool) fyne.CanvasObject {
	operation := "deliver"
	title, control, previewText := "Delivery source", "Sign and upload", "Review the local checksums and exact storage paths before uploading."
	if register {
		operation = "register"
		title, control, previewText = "Update release", "Sign and register", "Select the same files used for delivery. The service verifies the stored files before registering this version. Enable Upload and register to send new files first."
	}
	fields := newReleaseFields(operation)
	profile := releaseEntry("", "Path to release.json")
	file := widget.NewMultiLineEntry()
	file.SetMinRowsVisible(2)
	file.SetPlaceHolder("One file per line")
	manifestRow := container.NewVBox(newGTLabel("Release manifest"), releasePath(win, profile, ".json"))
	fileRow := container.NewVBox(newGTLabel("Local files"), releasePath(win, file, ".zip", ".exe", ".gz", ".sha256"))
	hint := releaseText("")
	useProfile := widget.NewCheck("Select matching files from release.json", nil)
	uploadFirst := widget.NewCheck("Upload and register", nil)
	if !register {
		uploadFirst.Hide()
	}
	input := container.NewVBox(fields.mode, fields.pluginRow, fields.packRow, fields.versionRow, useProfile, manifestRow, fileRow, uploadFirst, hint)
	var surface *container.ThemeOverride
	state := newGTValueLabel("Review required")
	progress := widget.NewProgressBar()
	progress.Hide()
	preview := container.NewStack()
	scroll := container.NewVScroll(preview)
	var reviewed *deliveryPlan
	var pending bool
	var revision int
	var cancel context.CancelFunc
	check := widget.NewButtonWithIcon("Preview paths", theme.SearchIcon(), nil)
	check.Importance = widget.HighImportance
	upload := widget.NewButtonWithIcon(control, theme.UploadIcon(), nil)
	upload.Importance = widget.HighImportance
	stop := widget.NewButtonWithIcon("Cancel", theme.MediaStopIcon(), func() {
		if cancel != nil {
			cancel()
		}
	})
	stop.Hide()
	setStatus := func(label string, accentColor color.NRGBA) {
		state.Color = accentColor
		setCanvasText(state, label)
	}
	setPreview := func(o fyne.CanvasObject) {
		preview.Objects = []fyne.CanvasObject{o}
		preview.Refresh()
		if surface != nil {
			surface.Refresh()
		}
		scroll.ScrollToTop()
	}
	invalidate := func(string) {
		revision++
		reviewed = nil
		upload.Disable()
		check.Importance = widget.HighImportance
		check.Refresh()
		if pending {
			return
		}
		setStatus("Review required", gtTextSecondary)
		message := previewText
		if uploadFirst.Checked {
			message = "Two signatures are required. The first approves the upload and replaces matching files. The second registers the verified files for this version."
		}
		info := releaseText(message)
		info.Wrapping = fyne.TextWrapWord
		setPreview(info)
	}
	file.OnChanged = invalidate
	profile.OnChanged = invalidate
	refreshFields := func() {
		kind := fields.kind()
		public := api.ReleaseScope(kind) == "public-demo"
		if public {
			useProfile.Show()
		} else {
			useProfile.Hide()
		}
		if kind == deliveryInventory || public && useProfile.Checked {
			manifestRow.Show()
			fileRow.Hide()
			hint.SetText("Prepare sorts public files into demos, examples and plugins. Review each destination and SHA-256 before signing.")
		} else {
			manifestRow.Hide()
			fileRow.Show()
			if public {
				hint.SetText("The selected release type determines the public folder. Matching filenames in that folder are shared across versions.")
			} else {
				hint.SetText("Private storage. Adjacent .sha256 files are included automatically.")
			}
		}
		input.Refresh()
		invalidate("")
	}
	useProfile.OnChanged = func(bool) { refreshFields() }
	uploadFirst.OnChanged = func(checked bool) {
		if checked {
			upload.SetText("Upload and register")
		} else {
			upload.SetText(control)
		}
		invalidate("")
	}
	fields.resetSource = func() {
		useProfile.SetChecked(false)
		uploadFirst.SetChecked(false)
		file.SetText("")
	}
	fields.bind(refreshFields)
	check.OnTapped = func() {
		if pending {
			return
		}
		invalidate("")
		request := fields.request(file.Text)
		if manifestRow.Visible() {
			request.path = profile.Text
		}
		rev := revision
		check.Disable()
		pending = true
		setStatus("Checking files", gtPrimary)
		setPreview(releaseText("Verifying sizes and SHA-256 hashes…"))
		go func() {
			plan, err := planReleaseFiles(request, register)
			fyne.Do(func() {
				pending = false
				check.Enable()
				if rev != revision {
					invalidate("")
					return
				}
				if err != nil {
					setStatus("Preview failed", accentError)
					setPreview(releaseText(err.Error()))
					return
				}
				reviewed = plan
				plan.uploadFirst = uploadFirst.Checked
				setStatus(plan.summary(), accentSuccess)
				setPreview(plan.preview())
				check.Importance = widget.MediumImportance
				check.Refresh()
				upload.Enable()
			})
		}()
	}
	upload.OnTapped = func() {
		plan := reviewed
		if pending || plan == nil {
			return
		}
		if g.stopDelivery != nil || g.releaseBrowser != nil && g.releaseBrowser.busy {
			dialog.ShowInformation("Request in progress", "Wait for the current publisher request to finish.", win)
			return
		}
		destinations := releaseText(strings.Join(plan.keys, "\n\n"))
		destinations.Wrapping = fyne.TextWrapBreak
		body := container.NewVScroll(destinations)
		body.SetMinSize(fyne.NewSize(460, 180))
		question := "Upload and replace matching files?"
		subject := plan.summary()
		if register {
			question = "Create or replace this registration?"
			subject = targetCaption(*plan.register)
			if plan.uploadFirst {
				question = "Replace matching files and register this version?"
			}
		}
		d := dialog.NewCustomConfirm(question, upload.Text, "Cancel", container.NewVBox(releaseText(subject), body), func(ok bool) {
			if !ok || pending || reviewed != plan || g.stopDelivery != nil {
				return
			}
			pending = true
			reviewed = nil
			upload.Disable()
			check.Disable()
			progress.SetValue(0)
			progress.Show()
			stop.Show()
			setStatus("Authorizing request", gtPrimary)
			session := g.publisherContext
			if session == nil || session.Err() != nil {
				pending = false
				check.Enable()
				progress.Hide()
				stop.Hide()
				setStatus("Publisher access required", accentError)
				return
			}
			ctx, stopUpload := context.WithCancel(session)
			cancel = stopUpload
			g.stopDelivery = cancel
			go func() {
				defer stopUpload()
				sign := func(challenge string) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					return g.performPIVSign(win, challenge, appendStatus, stopUpload)
				}
				var registered []api.StoredRelease
				uploaded, err := plan.execute(ctx, func() error {
					return api.UploadRelease(ctx, plan.upload, sign, func(name string, sent, total int64) {
						if total <= 0 {
							return
						}
						fyne.Do(func() {
							setStatus("Uploading", gtPrimary)
							progress.TextFormatter = func() string {
								return fmt.Sprintf("%.0f%%  ·  %s", 100*float64(sent)/float64(total), filepath.Base(name))
							}
							progress.SetValue(float64(sent) / float64(total))
						})
					})
				}, func() error {
					fyne.Do(func() { setStatus("Registering version", gtPrimary); progress.Hide() })
					var err error
					registered, err = api.ManageRelease(ctx, *plan.register, sign)
					return err
				})
				cancelled := ctx.Err() != nil
				fyne.Do(func() {
					pending = false
					cancel, g.stopDelivery = nil, nil
					progress.Hide()
					stop.Hide()
					check.Enable()
					if session.Err() != nil {
						setStatus("Request cancelled", accentUpdate)
						return
					}
					if register && uploaded && (cancelled || err != nil) {
						uploadFirst.SetChecked(false)
						setStatus("Uploaded  ·  registration incomplete", accentUpdate)
						detail := "Files were uploaded. Check Manage releases before retrying registration without another upload."
						if err != nil {
							detail += "\n" + err.Error()
						}
						dialog.ShowInformation("Registration incomplete", detail, win)
						return
					}
					if cancelled {
						setStatus("Request cancelled", accentUpdate)
						return
					}
					if err != nil {
						setStatus("Request failed", accentError)
						dialog.ShowError(err, win)
						return
					}
					if register {
						if b := g.releaseBrowser; b != nil && b.loaded && session.Err() == nil {
							b.replaceStream(*plan.register, registered)
							b.source = registrySource
							b.render()
						}
						setStatus("Registered  ·  "+plan.summary(), accentSuccess)
						appendStatus("Registered %s", targetCaption(*plan.register))
						return
					}
					if b := g.releaseBrowser; b != nil && b.loaded && session.Err() == nil {
						b.warning = "Files uploaded · refresh inventory"
						b.render()
					}
					setStatus("Uploaded  ·  "+plan.summary(), accentSuccess)
					appendStatus("Delivered %d verified files for %s", len(plan.keys), plan.upload.Plugin)
				})
			}()
		}, win)
		d.Show()
	}
	left := releaseSection(title, container.NewBorder(nil, check, nil, nil, container.NewVScroll(input)))
	actions := container.NewVBox(progress, stop, upload)
	right := releaseSection("Destination paths", container.NewBorder(container.NewPadded(state), actions, nil, nil, scroll))
	columns := container.NewHSplit(left, right)
	columns.Offset = .41
	if register {
		g.registrationFields = fields
		g.registrationProfile = profile
		g.registrationFile = file
		g.registrationFromProfile = useProfile
		g.registrationUpload = uploadFirst
	} else {
		g.deliveryProfile, g.deliveryFields = profile, fields
	}
	surface = publisherSurface(container.NewPadded(columns))
	return surface
}

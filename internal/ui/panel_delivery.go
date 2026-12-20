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

const (
	deliveryInventory   = "Prepared release"
	deliveryPublic      = "Public download"
	deliverySystem      = "System update"
	deliveryIntegration = "Integration pack"
)

type deliveryInput struct {
	mode, path, plugin, version, pack string
}

type deliveryPlan struct {
	upload api.ReleaseUpload
	keys   []string
	bytes  int64
}

// The preview and upload share one immutable batch, including the hashes and
// exact remote names. No network request or token is needed to review it.
func planDelivery(request deliveryInput) (*deliveryPlan, error) {
	in := api.ReleaseUpload{Plugin: request.plugin}
	if strings.TrimSpace(request.path) == "" {
		return nil, errors.New("select a release manifest or file")
	}
	path, err := filepath.Abs(request.path)
	if err != nil {
		return nil, err
	}
	switch request.mode {
	case deliveryInventory:
		r, err := publishing.LoadRelease(path)
		if err != nil {
			return nil, err
		}
		in.Plugin, in.Scope = r.Slug, "public-demo"
		for _, a := range r.Artifacts {
			in.Artifacts = append(in.Artifacts, api.UploadArtifact{
				Name: filepath.Base(a.Path), Path: filepath.Join(filepath.Dir(path), a.Path), Size: a.Size, SHA256: a.SHA256,
			})
		}
	case deliveryPublic, deliverySystem, deliveryIntegration:
		switch request.mode {
		case deliveryPublic:
			in.Scope = "public-demo"
		case deliverySystem:
			in.Scope, in.Version = "system", request.version
		case deliveryIntegration:
			in.Scope, in.Version, in.PackID = "integration-pack", request.version, request.pack
		}
		files, err := api.NewUploadArtifacts(path)
		if err != nil {
			return nil, err
		}
		in.Artifacts = files
	default:
		return nil, errors.New("select a delivery type")
	}
	if len(in.Artifacts) == 0 || len(in.Artifacts) > 64 {
		return nil, errors.New("select between 1 and 64 files")
	}
	plan := &deliveryPlan{upload: in}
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

func (g *GUIApp) buildDeliveryPanel(win fyne.Window, appendStatus func(string, ...any)) fyne.CanvasObject {
	mode := widget.NewSelect([]string{deliveryInventory, deliveryPublic, deliverySystem, deliveryIntegration}, nil)
	profile := releaseEntry("", "Path to release.json")
	file := releaseEntry("", "ZIP, EXE, TAR.GZ or SHA-256")
	plugin := releaseEntry("", "e.g. GorgeousCore")
	version := releaseEntry("", "e.g. GT-C-1-Beta-1-General")
	pack := releaseEntry("", "Integration pack ID")
	manifestRow := container.NewVBox(newGTLabel("Release manifest"), releasePath(win, profile, ".json"))
	fileRow := container.NewVBox(newGTLabel("Local file"), releasePath(win, file, ".zip", ".exe", ".gz", ".sha256"), newGTLabel("Plugin"), plugin)
	versionRow := container.NewVBox(newGTLabel("Release version"), version)
	packRow := container.NewVBox(newGTLabel("Pack ID"), pack)
	hint := releaseText("")
	input := container.NewVBox(mode, manifestRow, fileRow, versionRow, packRow, hint)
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
	upload := widget.NewButtonWithIcon("Sign and upload", theme.UploadIcon(), nil)
	upload.Importance = widget.HighImportance
	stop := widget.NewButtonWithIcon("Cancel upload", theme.MediaStopIcon(), func() {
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
		info := releaseText("Preview verifies local files and shows the destination of every download and checksum. Upload requires confirmation and a YubiKey signature.")
		info.Wrapping = fyne.TextWrapWord
		setPreview(info)
	}
	for _, e := range []*widget.Entry{profile, file, plugin, version, pack} {
		e.OnChanged = invalidate
	}
	mode.OnChanged = func(selection string) {
		manifestRow.Hide()
		fileRow.Hide()
		versionRow.Hide()
		packRow.Hide()
		if selection == deliveryInventory {
			manifestRow.Show()
			hint.SetText("Public downloads from Prepare. Includes demos, examples, encrypted plugins and their SHA-256 files.")
		} else {
			fileRow.Show()
			if selection == deliveryPublic {
				hint.SetText("Anyone can download this file. For encrypted plugin builds, use Prepared release to verify the ZIP first.")
			} else {
				versionRow.Show()
				if selection == deliveryIntegration {
					packRow.Show()
				}
				hint.SetText("Private storage. An adjacent .sha256 checksum is included when available.")
			}
		}
		input.Refresh()
		invalidate("")
	}
	mode.SetSelected(deliveryInventory)
	check.OnTapped = func() {
		if pending {
			return
		}
		invalidate("")
		request := deliveryInput{mode.Selected, file.Text, plugin.Text, version.Text, pack.Text}
		if request.mode == deliveryInventory {
			request.path = profile.Text
		}
		rev := revision
		check.Disable()
		pending = true
		setStatus("Checking files", gtPrimary)
		setPreview(releaseText("Verifying sizes and SHA-256 hashes…"))
		go func() {
			plan, err := planDelivery(request)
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
		destinations := releaseText(strings.Join(plan.keys, "\n\n"))
		destinations.Wrapping = fyne.TextWrapBreak
		body := container.NewVScroll(destinations)
		body.SetMinSize(fyne.NewSize(460, 180))
		d := dialog.NewCustomConfirm("Upload these files?", "Sign and upload", "Cancel", container.NewVBox(newGTValueLabel(plan.summary()), body), func(ok bool) {
			if !ok || pending || reviewed != plan {
				return
			}
			pending = true
			reviewed = nil
			upload.Disable()
			check.Disable()
			progress.SetValue(0)
			progress.Show()
			stop.Show()
			setStatus("Authorizing upload", gtPrimary)
			ctx, stopUpload := context.WithCancel(context.Background())
			cancel = stopUpload
			g.stopDelivery = cancel
			go func() {
				defer stopUpload()
				err := api.UploadRelease(ctx, plan.upload, func(challenge string) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					return g.performPIVSign(win, challenge, appendStatus, stopUpload)
				}, func(name string, sent, total int64) {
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
				cancelled := ctx.Err() != nil
				fyne.Do(func() {
					pending = false
					cancel, g.stopDelivery = nil, nil
					progress.Hide()
					stop.Hide()
					check.Enable()
					if cancelled {
						setStatus("Upload cancelled", accentUpdate)
						return
					}
					if err != nil {
						setStatus("Upload failed", accentError)
						dialog.ShowError(err, win)
						return
					}
					setStatus("Uploaded  ·  "+plan.summary(), accentSuccess)
					appendStatus("Delivered %d verified files for %s", len(plan.keys), plan.upload.Plugin)
				})
			}()
		}, win)
		d.Show()
	}
	left := releaseSection("Delivery source", container.NewBorder(nil, check, nil, nil, container.NewVScroll(input)))
	actions := container.NewVBox(progress, stop, upload)
	right := releaseSection("Destination paths", container.NewBorder(container.NewPadded(state), actions, nil, nil, scroll))
	columns := container.NewHSplit(left, right)
	columns.Offset = .41
	g.deliveryProfile, g.deliverySlug = profile, plugin
	surface = publisherSurface(container.NewPadded(columns))
	return surface
}

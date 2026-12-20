//go:build cgo

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/config"
	"gorgeous-installer/internal/integrationpack"
)

// SystemManifest represents the JSON manifest required for GT ecosystem packs.
type SystemManifest struct {
	PackType     string   `json:"PackType"`
	ID           string   `json:"SystemId"`
	Version      string   `json:"Version"`
	Name         string   `json:"Name"`
	Description  string   `json:"Description"`
	IsCoreSystem bool     `json:"bIsCoreSystem"`
	PayloadPaths []string `json:"PayloadPaths"`
}

// On initial registration the catalog needs the owning plugin's relative paths
// to distinguish an installable system from a whole-plugin update.
func packRegistrationPaths(paths []string) (source, content []string) {
	for _, path := range paths {
		path = filepath.ToSlash(filepath.Clean(strings.ReplaceAll(path, "\\", "/")))
		if !filepath.IsLocal(path) {
			continue
		}
		root, _, _ := strings.Cut(path, "/")
		switch strings.ToLower(root) {
		case "source":
			source = append(source, path)
		case "content":
			content = append(content, path)
		}
	}
	return source, content
}

func (g *GUIApp) buildPublisherPanel(win fyne.Window, appendStatus func(string, ...any), openPrepare func()) fyne.CanvasObject {
	var loadedManifest *SystemManifest
	var requestedID string

	var versions []versionEntry

	packManifestIDLbl := newGTValueLabel("-")
	packManifestNameLbl := newGTValueLabel("-")
	pluginManifestIDLbl := newGTValueLabel("-")
	pluginManifestNameLbl := newGTValueLabel("-")

	changelogEntry := widget.NewEntry()
	changelogEntry.SetPlaceHolder("https://example.com/releases/v1.0")

	const automaticHint = "Patches are automatic when they save over 10% against the cached ZIP."
	uploadHint := releaseText(automaticHint)
	forceFull := widget.NewCheck("Force full ZIP", func(checked bool) {
		if checked {
			uploadHint.SetText("Upload the entire archive as the new base for future patches.")
		} else {
			uploadHint.SetText(automaticHint)
		}
	})

	var publishBtn, offlinePublishBtn *accentButton
	installerType := "Source"

	packEntriesBox := container.NewVBox()
	pluginEntriesBox := container.NewVBox()

	var updateList func()
	updateList = func() {
		packEntriesBox.RemoveAll()
		pluginEntriesBox.RemoveAll()
		for i, v := range versions {
			entry := func() fyne.CanvasObject {
				lbl := releaseText(v.sourcePath)
				del := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
					versions = append(versions[:i], versions[i+1:]...)
					if len(versions) == 0 {
						loadedManifest = nil
						for _, label := range []*canvas.Text{packManifestIDLbl, packManifestNameLbl, pluginManifestIDLbl, pluginManifestNameLbl} {
							setCanvasText(label, "–")
						}
						publishBtn.SetEnabled(false)
						offlinePublishBtn.SetEnabled(false)
					}
					updateList()
				})
				return container.NewBorder(nil, nil, newGTValueLabel("UE "+v.ueVer), del, lbl)
			}
			packEntriesBox.Add(entry())
			pluginEntriesBox.Add(entry())
		}
	}
	acceptSource := func(id, version string) bool {
		if requestedID != "" && requestedID != id {
			dialog.ShowError(fmt.Errorf("this update targets %s, but the selected source belongs to %s", requestedID, id), win)
			return false
		}
		if !filepath.IsLocal(version) || strings.ContainsAny(version, "/\\:") {
			dialog.ShowError(fmt.Errorf("enter an Unreal Engine version or Universal"), win)
			return false
		}
		if loadedManifest != nil && !strings.EqualFold(loadedManifest.ID, id) {
			dialog.ShowError(fmt.Errorf("all sources must belong to %s", loadedManifest.ID), win)
			return false
		}
		for _, source := range versions {
			if strings.EqualFold(source.ueVer, version) {
				dialog.ShowError(fmt.Errorf("UE %s already has a source", version), win)
				return false
			}
		}
		return true
	}

	ueVerEntry := widget.NewEntry()
	ueVerEntry.SetPlaceHolder("e.g. 5.4")

	sysVerEntry := widget.NewEntry()
	sysVerEntry.SetPlaceHolder("Semantic version, e.g. 1.0.0")

	installerSysVerEntry := widget.NewEntry()
	installerSysVerEntry.SetPlaceHolder("Semantic version, e.g. 1.0.0")

	pluginUeVerEntry := widget.NewEntry()
	pluginUeVerEntry.SetPlaceHolder("e.g. 5.4 or Universal")

	pluginSysVerEntry := widget.NewEntry()
	pluginSysVerEntry.SetPlaceHolder("Plugin version, e.g. 1.0.0")

	pluginPathEntry := widget.NewEntry()
	pluginPathEntry.SetPlaceHolder("Path to Plugin Folder...")

	infoBtn := widget.NewButtonWithIcon("", theme.InfoIcon(), func() {
		dialog.ShowInformation("Version Info", "Enter a specific Unreal Engine version (e.g. '5.4') or 'Universal' to skip engine version matching for plugins that natively support multiple versions.", win)
	})

	pluginAddBtn := widget.NewButtonWithIcon("Add", theme.ContentAddIcon(), func() {
		if pluginUeVerEntry.Text == "" || pluginPathEntry.Text == "" {
			return
		}

		dialog.ShowInformation("Reminder: Version Compatibility", "Before deploying, ensure you have checked version compatibility across the core general systems!\n\nPrecheck on every Unreal version you want to publish if the blueprint systems that natively ship with plugin updates work. If not, you must deploy a patch for those versions alongside the Universal one.", win)

		pluginID, friendlyName, versionName, err := ParsePluginInfo(pluginPathEntry.Text)
		if err != nil {
			g.showAnimatedDialog("Error", err.Error(), true)
			return
		}

		if !acceptSource(pluginID, pluginUeVerEntry.Text) {
			return
		}
		if loadedManifest == nil {
			loadedManifest = &SystemManifest{
				ID:   pluginID,
				Name: friendlyName,
			}
			setCanvasText(packManifestIDLbl, pluginID)
			setCanvasText(packManifestNameLbl, friendlyName)
			setCanvasText(pluginManifestIDLbl, pluginID)
			setCanvasText(pluginManifestNameLbl, friendlyName)
			if pluginSysVerEntry.Text == "" {
				pluginSysVerEntry.SetText(versionName)
			}

			if publishBtn != nil {
				publishBtn.SetEnabled(true)
			}
			if offlinePublishBtn != nil {
				offlinePublishBtn.SetEnabled(true)
			}
		}

		versions = append(versions, versionEntry{
			ueVer:      pluginUeVerEntry.Text,
			sourcePath: pluginPathEntry.Text,
		})
		pluginUeVerEntry.SetText("")
		pluginPathEntry.SetText("")
		if updateList != nil {
			updateList()
		}
	})

	pathEntry := widget.NewEntry()
	pathEntry.SetPlaceHolder("Path to System Folder...")

	addBtn := widget.NewButtonWithIcon("Add", theme.ContentAddIcon(), func() {
		if ueVerEntry.Text == "" || pathEntry.Text == "" {
			return
		}

		manifestPath := filepath.Join(pathEntry.Text, "SystemManifest.json")
		if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
			g.showAnimatedDialog("Error", "SystemManifest.json not found in selected directory", true)
			return
		}
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			g.showAnimatedDialog("Error", "failed to read SystemManifest.json", true)
			return
		}
		var localM SystemManifest
		if err := json.Unmarshal(data, &localM); err != nil {
			g.showAnimatedDialog("Error", "failed to parse SystemManifest.json", true)
			return
		}

		if !acceptSource(localM.ID, ueVerEntry.Text) {
			return
		}
		if loadedManifest == nil {
			loadedManifest = &localM
			setCanvasText(packManifestIDLbl, localM.ID)
			setCanvasText(packManifestNameLbl, localM.Name)
			setCanvasText(pluginManifestIDLbl, localM.ID)
			setCanvasText(pluginManifestNameLbl, localM.Name)
			if sysVerEntry.Text == "" {
				sysVerEntry.SetText(localM.Version)
			}

			if publishBtn != nil {
				publishBtn.SetEnabled(true)
			}
			if offlinePublishBtn != nil {
				offlinePublishBtn.SetEnabled(true)
			}
		}

		versions = append(versions, versionEntry{
			ueVer:      ueVerEntry.Text,
			sourcePath: pathEntry.Text,
		})
		ueVerEntry.SetText("")
		pathEntry.SetText("")
		updateList()
	})

	var publishMode string = "Pack Update"

	installerPathEntry := widget.NewEntry()
	installerPath := "."
	if _, err := os.Stat("go.mod"); os.IsNotExist(err) {
		if _, err := os.Stat("../go.mod"); err == nil {
			installerPath = ".."
		}
	}
	// Resolve to absolute so the entry is unambiguous and build.sh can always be found.
	if abs, err := filepath.Abs(installerPath); err == nil {
		installerPath = abs
	}
	installerPathEntry.SetText(installerPath)

	publishBtn = newAccentButton("Sign and publish", accentInstall, func() {
		publishMode, versions, loadedManifest := publishMode, append([]versionEntry(nil), versions...), loadedManifest
		sourceDir := installerPathEntry.Text
		fullOnly := forceFull.Checked
		sysVer := sysVerEntry.Text
		if publishMode == "Plugin Update" {
			sysVer = pluginSysVerEntry.Text
		} else if publishMode == "Installer Update" {
			sysVer = installerSysVerEntry.Text
		}
		if sysVer != "" && !strings.HasPrefix(sysVer, "v") {
			sysVer = "v" + sysVer
		}
		if sysVer == "" {
			dialog.ShowError(fmt.Errorf("enter a release version"), win)
			return
		}
		var sysID, sysName, sysDesc string
		isInstallerBinary := false

		runPublish := func() {
			session := g.publisherContext
			if session == nil || session.Err() != nil {
				return
			}
			if !filepath.IsLocal(sysID) || filepath.Base(sysID) != sysID || strings.ContainsAny(sysID, "/\\") {
				g.showAnimatedDialog("Error", "Invalid system ID.", true)
				return
			}
			notes := changelogEntry.Text
			if strings.TrimSpace(notes) == "" {
				g.showAnimatedDialog("Error", "please provide a release notes URL", true)
				return
			}

			publishBtn.SetRunning(true)
			publishBtn.SetEnabled(false)

			// Create and show progress dialog synchronously on the main thread.
			// Do NOT wrap in fyne.Do here — the goroutine below would otherwise
			// race against the deferred Show and see a nil progress pointer,
			// causing the dialog to flash and vanish instantly.
			statusLbl := widget.NewLabel("Starting publish workflow for " + sysName + "...")
			statusLbl.Wrapping = fyne.TextWrapWord
			progBar := widget.NewProgressBar()
			progBar.Max = 4
			progBar.SetValue(0)
			content := container.NewVBox(statusLbl, progBar)
			progress := dialog.NewCustom("Publish Progress", "Hide to Background", content, win)
			progress.Show()

			updateStatus := func(msg string, args ...any) {
				text := fmt.Sprintf(msg, args...)
				appendStatus("%s", text)
				fyne.Do(func() {
					if statusLbl != nil {
						statusLbl.SetText(text)
					}
				})
			}

			go func() {
				updateStatus("1. Building the update ZIP…")

				tempDir, err := os.MkdirTemp("", "gorgeous-online-*")
				if err != nil {
					fyne.Do(func() {
						if progress != nil {
							progress.Hide()
						}
						appendStatus("Failed to create temp dir: %v", err)
						publishBtn.SetRunning(false)
						publishBtn.SetEnabled(true)
					})
					return
				}
				defer os.RemoveAll(tempDir)

				packsDir := filepath.Join(tempDir, "packs")
				os.MkdirAll(packsDir, 0755)

				zipPath := filepath.Join(tempDir, "payload.zip")
				targetPlugin := sysID

				if publishMode == "Installer Update" {
					// Read srcDir synchronously — installerPathEntry already holds
					// the absolute path after the rebuild step patched it.
					srcDir := sourceDir
					if srcDir == "" {
						srcDir = "."
					}

					archiveRoot := srcDir
					if !isInstallerBinary {
						archiveRoot = srcDir
					} else {
						var buildDir string
						if filepath.Base(srcDir) == "build" {
							buildDir = srcDir
						} else {
							buildDir = filepath.Join(srcDir, "build")
							if _, err := os.Stat(buildDir); os.IsNotExist(err) {
								if _, errBin := os.Stat(filepath.Join(srcDir, "gorgeous-installer")); errBin == nil {
									buildDir = srcDir
								} else if _, errExe := os.Stat(filepath.Join(srcDir, "gorgeous-installer.exe")); errExe == nil {
									buildDir = srcDir
								} else {
									fyne.Do(func() {
										if progress != nil {
											progress.Hide()
										}
										appendStatus("Zip failed: chdir build: no such file or directory. Please build first.")
										publishBtn.SetRunning(false)
										publishBtn.SetEnabled(true)
									})
									return
								}
							}
						}
						archiveRoot = buildDir
					}
					if err := writePublisherZIP(archiveRoot, zipPath, !isInstallerBinary); err != nil {
						fyne.Do(func() {
							if progress != nil {
								progress.Hide()
							}
							appendStatus("Zip failed: %v", err)
							publishBtn.SetRunning(false)
							publishBtn.SetEnabled(true)
						})
						return
					}
				} else {
					// PLUGIN OR PACK UPDATE MODE
					var availVersions []config.PackVersion

					// Determine actualPluginName from first version's sourcePath
					firstPluginRoot := versions[0].sourcePath
					for firstPluginRoot != "" && firstPluginRoot != string(filepath.Separator) && firstPluginRoot != "." {
						matches, _ := filepath.Glob(filepath.Join(firstPluginRoot, "*.uplugin"))
						if len(matches) > 0 {
							break
						}
						parent := filepath.Dir(firstPluginRoot)
						if parent == firstPluginRoot {
							firstPluginRoot = versions[0].sourcePath
							break
						}
						firstPluginRoot = parent
					}
					targetPlugin = filepath.Base(firstPluginRoot)
					// The checkout's folder name can differ from the actual plugin ID.
					if id, _, _, err := ParsePluginInfo(firstPluginRoot); err == nil {
						targetPlugin = id
					}

					for _, v := range versions {
						packName := fmt.Sprintf("%s-%s", loadedManifest.ID, v.ueVer)
						packPath := filepath.Join(packsDir, packName)
						os.MkdirAll(packPath, 0755)

						vPluginRoot := v.sourcePath
						for vPluginRoot != "" && vPluginRoot != string(filepath.Separator) && vPluginRoot != "." {
							matches, _ := filepath.Glob(filepath.Join(vPluginRoot, "*.uplugin"))
							if len(matches) > 0 {
								break
							}
							parent := filepath.Dir(vPluginRoot)
							if parent == vPluginRoot {
								vPluginRoot = v.sourcePath
								break
							}
							vPluginRoot = parent
						}

						var exclusions []string

						if publishMode == "Plugin Update" {
							// Exclude all systems where !IsCoreSystem
							filepath.Walk(vPluginRoot, func(p string, info os.FileInfo, err error) error {
								if err != nil {
									return nil
								}
								if info.IsDir() {
									base := info.Name()
									if base == ".git" || base == "Binaries" || base == "Intermediate" || base == "Saved" || base == "DerivedDataCache" || base == ".vs" {
										return filepath.SkipDir
									}
								}
								if !info.IsDir() && info.Name() == "SystemManifest.json" {
									if b, err := os.ReadFile(p); err == nil {
										var m SystemManifest
										if json.Unmarshal(b, &m) == nil {
											if !m.IsCoreSystem {
												exclusions = append(exclusions, m.PayloadPaths...)
											}
										}
									}
								}
								return nil
							})

							// For Plugin update, copy the whole vPluginRoot
							copyDirFiltered(vPluginRoot, packPath, exclusions)

						} else {
							// Pack Update Mode
							// Pack updates should include non-core systems only (core systems go in plugin updates)
							var pathsToCopy []string
							if len(loadedManifest.PayloadPaths) > 0 {
								pathsToCopy = loadedManifest.PayloadPaths
							} else {
								pathsToCopy = []string{"."}
							}

							var exclusions []string

							// Exclude core systems from pack updates (they should be in plugin updates)
							filepath.Walk(vPluginRoot, func(p string, info os.FileInfo, err error) error {
								if err != nil {
									return nil
								}
								if info.IsDir() {
									base := info.Name()
									if base == ".git" || base == "Binaries" || base == "Intermediate" || base == "Saved" || base == "DerivedDataCache" || base == ".vs" {
										return filepath.SkipDir
									}
								}
								if !info.IsDir() && info.Name() == "SystemManifest.json" {
									if b, err := os.ReadFile(p); err == nil {
										var m SystemManifest
										if json.Unmarshal(b, &m) == nil {
											if m.IsCoreSystem || m.PackType == integrationpack.Kind {
												exclusions = append(exclusions, m.PayloadPaths...)
											}
										}
									}
								}
								return nil
							})

							for _, relPath := range pathsToCopy {
								src := filepath.Join(vPluginRoot, relPath)
								dst := filepath.Join(packPath, relPath)

								if info, err := os.Stat(src); err == nil {
									if info.IsDir() {
										os.MkdirAll(dst, 0755)
										copyDirFiltered(src, dst, exclusions)
									} else {
										os.MkdirAll(filepath.Dir(dst), 0755)
										copyFile(src, dst)
									}
								}
							}
						}

						availVersions = append(availVersions, config.PackVersion{
							Version: v.ueVer,
							Path:    fmt.Sprintf("packs/%s", packName),
							SHAFile: fmt.Sprintf("packs/%s.sha256", packName),
						})
					}

					if len(availVersions) > 1 {
						var allVersions []string
						for _, pv := range availVersions {
							allVersions = append(allVersions, pv.Version)
						}
						availVersions = append(availVersions, config.PackVersion{
							Version:           "Universal",
							Path:              "packs",
							SupportedVersions: allVersions,
						})
					}

					cfg := config.Config{
						PackName:          loadedManifest.ID,
						PackType:          "hybrid",
						PluginName:        targetPlugin,
						AvailableVersions: availVersions,
					}
					cfgData, _ := json.MarshalIndent(cfg, "", "  ")
					os.WriteFile(filepath.Join(tempDir, "config.json"), cfgData, 0644)

					if err := writePublisherZIP(tempDir, zipPath, false); err != nil {
						fyne.Do(func() {
							if progress != nil {
								progress.Hide()
							}
							appendStatus("Zip failed: %v", err)
							publishBtn.SetRunning(false)
							publishBtn.SetEnabled(true)
						})
						return
					}
				}
				fyne.Do(func() { progBar.SetValue(1) })

				// The challenge has a short lifetime. Ask only after ZIP creation.
				updateStatus("2. Requesting the publishing challenge and update base…")
				challenge, err := api.RequestPublishChallenge(session, sysID)

				var regData *api.SystemRegistrationData
				if err != nil {
					if err == api.ErrSystemNotFound {
						regChan := make(chan *api.SystemRegistrationData, 1)
						fyne.Do(func() {
							if session.Err() != nil {
								return
							}
							if progress != nil {
								progress.Hide()
							}
							targetPluginEntry := widget.NewEntry()
							targetPluginEntry.SetText(targetPlugin)
							displayNameEntry := widget.NewEntry()
							displayNameEntry.SetText(sysName)
							descEntry := widget.NewMultiLineEntry()
							descEntry.SetText(sysDesc)
							isCoreCheck := widget.NewCheck("Is Core System?", nil)
							var sourcePaths, contentPaths []string

							formItems := []*widget.FormItem{
								widget.NewFormItem("Target Plugin", targetPluginEntry),
								widget.NewFormItem("Display Name", displayNameEntry),
								widget.NewFormItem("Description", descEntry),
							}
							if publishMode == "Pack Update" {
								isCoreCheck.SetChecked(loadedManifest.IsCoreSystem)
								sourcePaths, contentPaths = packRegistrationPaths(loadedManifest.PayloadPaths)
								formItems = append(formItems, widget.NewFormItem("", isCoreCheck))
							}

							dialog.ShowForm("System Not Found - Register as new Pack?", "Register", "Cancel", formItems, func(b bool) {
								if b {
									regChan <- &api.SystemRegistrationData{
										TargetPluginName: targetPluginEntry.Text,
										DisplayName:      displayNameEntry.Text,
										Description:      descEntry.Text,
										IsCoreSystem:     publishMode == "Pack Update" && isCoreCheck.Checked,
										SourcePaths:      sourcePaths,
										ContentPaths:     contentPaths,
									}
								} else {
									regChan <- nil
								}
							}, win)
						})

						select {
						case regData = <-regChan:
						case <-session.Done():
						}
						if regData == nil {
							fyne.Do(func() {
								appendStatus("Publish cancelled (registration aborted).")
								publishBtn.SetRunning(false)
								publishBtn.SetEnabled(true)
							})
							return
						}

						fyne.Do(func() {
							if progress != nil && session.Err() == nil {
								progress.Show()
							}
						})
						// The challenge fetched from the first call is already valid and will be signed.
					} else {
						fyne.Do(func() {
							if progress != nil {
								progress.Hide()
							}
							appendStatus("Failed to fetch challenge: %v", err)
							publishBtn.SetRunning(false)
							publishBtn.SetEnabled(true)
						})
						return
					}
				}
				fyne.Do(func() { progBar.SetValue(2) })

				updateStatus("3. Signing challenge with YubiKey (PIV)…")
				signature, err := g.performPIVSign(win, challenge.Challenge, appendStatus, nil)
				if err != nil {
					fyne.Do(func() {
						progress.Hide()
						publishBtn.SetRunning(false)
						publishBtn.SetEnabled(true)
						if session.Err() == nil {
							dialog.ShowError(err, win)
						}
					})
					return
				}
				updateStatus("PIV Signature acquired successfully.")
				fyne.Do(func() {
					if progBar != nil {
						progBar.SetValue(3)
					}
				})

				var minCoreVer string
				if publishMode == "Plugin Update" && len(versions) > 0 {
					minCoreVer = FindMinimumCoreVersion(versions[0].sourcePath)
				}

				updateStatus("4. Checking the ZIP and preparing the upload…")
				request := api.PublishRequest{
					Version: sysVer, Changelog: notes, Signature: signature,
					MinimumCoreVersion: minCoreVer,
				}
				if regData != nil {
					request.TargetPluginName = regData.TargetPluginName
					request.DisplayName = regData.DisplayName
					request.Description = regData.Description
					request.IsCoreSystem = &regData.IsCoreSystem
					request.SourcePaths = regData.SourcePaths
					request.ContentPaths = regData.ContentPaths
					if regData.MinimumCoreVersion != "" {
						request.MinimumCoreVersion = regData.MinimumCoreVersion
					}
				}
				base := challenge.DeltaBase
				if fullOnly {
					base = nil
				}
				summary, err := api.PublishSystem(session, sysID, request, zipPath, base, updateStatus)
				if err != nil {
					fyne.Do(func() {
						if progress != nil {
							progress.Hide()
						}
						appendStatus("API upload failed: %v", err)
						if session.Err() == nil {
							g.showAnimatedDialog("Publish interrupted", err.Error(), true)
						}
						publishBtn.SetRunning(false)
						publishBtn.SetEnabled(true)
					})
					return
				}
				fyne.Do(func() {
					if progBar != nil {
						progBar.SetValue(4)
					}
				})

				fyne.Do(func() {
					if progress != nil {
						progress.Hide()
					}
					publishBtn.SetRunning(false)
					publishBtn.SetEnabled(true)
					changelogEntry.SetText("")
					appendStatus("Published %s · %s", sysName, summary)
					g.showAnimatedDialog("Published", sysName+" "+sysVer+"\n"+summary, false)
				})
			}()
		}

		if publishMode == "Installer Update" {
			if installerType == "Source" {
				sysID = "GorgeousInstaller-Source"
				sysName = "Gorgeous Installer (Source)"
				sysDesc = "Core Installer Source"
				isInstallerBinary = false
			} else {
				sysID = "GorgeousInstaller-Bin"
				sysName = "Gorgeous Installer (Binary)"
				sysDesc = "Core Installer Binary"
				isInstallerBinary = true
			}
			sysVerForBuild := installerSysVerEntry.Text
			g.promptVersionAndRebuild(win, sysVerForBuild, installerPathEntry.Text, isInstallerBinary, func() {
				runPublish()
			}, appendStatus)
			return
		}

		if loadedManifest == nil {
			return
		}
		if loadedManifest.PackType == integrationpack.Kind {
			g.showAnimatedDialog("Integration Pack", "Export the integration pack locally, then choose Integration pack under Deliver files.", false)
			return
		}
		sysID = loadedManifest.ID
		sysName = loadedManifest.Name
		sysDesc = loadedManifest.Description
		runPublish()
	})
	publishBtn.SetEnabled(false)

	offlinePublishBtn = newAccentButton("Export locally", gtBg4, func() {
		publishMode, versions := publishMode, append([]versionEntry(nil), versions...)
		sysVer := sysVerEntry.Text
		var manifestToPass *SystemManifest = loadedManifest

		if publishMode == "Installer Update" {
			sysVer = installerSysVerEntry.Text
			if installerType == "Source" {
				manifestToPass = &SystemManifest{
					ID:   "GorgeousInstaller-Source",
					Name: "Gorgeous Installer (Source)",
				}
			} else {
				manifestToPass = &SystemManifest{
					ID:   "GorgeousInstaller-Bin",
					Name: "Gorgeous Installer (Binary)",
				}
			}
			if sysVer != "" && !strings.HasPrefix(sysVer, "v") {
				sysVer = "v" + sysVer
			}
			manifestForCapture := manifestToPass
			sysVerForCapture := sysVer
			g.promptVersionAndRebuild(win, installerSysVerEntry.Text, installerPathEntry.Text, installerType == "Binary", func() {
				g.showOfflinePublisherDialog(win, publishMode, manifestForCapture, versions, installerPathEntry.Text, sysVerForCapture, appendStatus)
			}, appendStatus)
			return
		}

		if publishMode == "Plugin Update" {
			sysVer = pluginSysVerEntry.Text
		}

		if sysVer != "" && !strings.HasPrefix(sysVer, "v") {
			sysVer = "v" + sysVer
		}
		g.showOfflinePublisherDialog(win, publishMode, manifestToPass, versions, installerPathEntry.Text, sysVer, appendStatus)
	})
	offlinePublishBtn.SetEnabled(false)
	installerTypeSelector := widget.NewRadioGroup([]string{"Source", "Binary"}, func(s string) { installerType = s })
	installerTypeSelector.Horizontal = true
	installerTypeSelector.Required = true
	installerTypeSelector.SetSelected("Source")
	installerSection := releaseSection("Installer update", container.New(layout.NewFormLayout(),
		newGTLabel("Payload"), installerTypeSelector,
		newGTLabel("Source"), releasePath(win, installerPathEntry),
		newGTLabel("Version"), installerSysVerEntry))

	// Keep file mapping and release actions in separate columns, so changing
	// the update type never hides the local-export or signed-publish controls.
	releaseSource := func(title string, id, name *canvas.Text, version, engine, path *widget.Entry, add *widget.Button, rows *fyne.Container, help fyne.CanvasObject) fyne.CanvasObject {
		versionRow := container.NewBorder(nil, nil, nil, help, engine)
		return releaseSection(title, container.NewVBox(
			container.New(layout.NewFormLayout(),
				newGTLabel("Identifier"), id,
				newGTLabel("Name"), name,
				newGTLabel("Version"), version,
				newGTLabel("Engine"), versionRow,
				newGTLabel("Source"), releasePath(win, path)),
			add, widget.NewSeparator(), rows))
	}
	system := releaseSource("System pack", packManifestIDLbl, packManifestNameLbl, sysVerEntry, ueVerEntry, pathEntry, addBtn, packEntriesBox, nil)
	plugin := releaseSource("Plugin update", pluginManifestIDLbl, pluginManifestNameLbl, pluginSysVerEntry, pluginUeVerEntry, pluginPathEntry, pluginAddBtn, pluginEntriesBox, infoBtn)
	inputs := container.NewStack()
	targetLabel := browserLine("", true)
	clearTarget := widget.NewButton("Clear target", nil)
	targetBar := container.NewBorder(nil, nil, nil, clearTarget, targetLabel)
	targetBar.Hide()
	clearTarget.OnTapped = func() { requestedID = ""; targetBar.Hide() }
	clearBuilder := func() {
		requestedID = ""
		targetBar.Hide()
		loadedManifest = nil
		versions = nil
		for _, label := range []*canvas.Text{packManifestIDLbl, packManifestNameLbl, pluginManifestIDLbl, pluginManifestNameLbl} {
			setCanvasText(label, "–")
		}
		for _, e := range []*widget.Entry{changelogEntry, ueVerEntry, sysVerEntry, installerSysVerEntry, pathEntry, pluginUeVerEntry, pluginSysVerEntry, pluginPathEntry} {
			e.SetText("")
		}
		updateList()
		publishBtn.SetEnabled(false)
		offlinePublishBtn.SetEnabled(false)
	}
	mode := widget.NewSelect([]string{"Pack Update", "Plugin Update", "Installer Update"}, func(s string) {
		if s != publishMode {
			clearBuilder()
		}
		publishMode = s
		panel := system
		switch s {
		case "Plugin Update":
			panel = plugin
		case "Installer Update":
			panel = installerSection
		}
		inputs.Objects = []fyne.CanvasObject{panel}
		inputs.Refresh()
		publishBtn.SetEnabled(s == "Installer Update" || loadedManifest != nil)
		offlinePublishBtn.SetEnabled(s == "Installer Update" || loadedManifest != nil)
	})
	mode.SetSelected(publishMode)
	source := container.NewVScroll(container.NewVBox(mode, targetBar, inputs))
	actions := container.NewVScroll(container.NewVBox(
		releaseSection("Local package", container.NewVBox(releaseText("Build offline installers and archives. Use Deliver files to upload a finished package."), offlinePublishBtn)),
		releaseSection("Publish an update", container.NewVBox(
			newGTLabel("Release notes URL"), changelogEntry,
			forceFull, uploadHint, publishBtn))))
	updates := container.NewHSplit(source, actions)
	updates.Offset = .58
	var tabs *container.AppTabs
	updateTabs := container.NewAppTabs(
		container.NewTabItem("Register files", g.buildDeliveryPanel(win, appendStatus, true)),
		container.NewTabItem("Build from source", container.NewPadded(updates)))
	editRelease := func(target api.StoredRelease, upload bool) {
		if g.stopDelivery != nil {
			dialog.ShowInformation("Upload in progress", "Wait for the current publisher request to finish.", win)
			return
		}
		if len(target.Version) == 81 {
			target.Version = strings.TrimPrefix(target.Version, "v")
		}
		g.registrationFields.selectTarget(target)
		g.registrationFromProfile.SetChecked(false)
		g.registrationUpload.SetChecked(upload)
		g.registrationFile.SetText(releaseLocalFiles(g.registrationProfile.Text, target))
		updateTabs.SelectIndex(0)
		tabs.SelectIndex(1)
	}
	openBuilder := func(system api.SystemItem) {
		next := "Plugin Update"
		if system.IsInstallerUpdate() {
			next = "Installer Update"
		} else if system.IsPackUpdate() {
			next = "Pack Update"
		}
		if system.IsInstallerUpdate() && system.SystemId != "GorgeousInstaller-Bin" && system.SystemId != "GorgeousInstaller-Source" {
			dialog.ShowInformation("Unknown installer target", system.SystemId, win)
			return
		}
		open := func() {
			if next == publishMode {
				clearBuilder()
			} else {
				mode.SetSelected(next)
			}
			if system.IsInstallerUpdate() {
				if system.SystemId == "GorgeousInstaller-Bin" {
					installerTypeSelector.SetSelected("Binary")
				} else {
					installerTypeSelector.SetSelected("Source")
				}
				publishBtn.SetEnabled(true)
				offlinePublishBtn.SetEnabled(true)
			} else {
				requestedID = system.SystemId
				targetLabel.SetText("Target  ·  " + requestedID)
				targetBar.Show()
			}
			updateTabs.SelectIndex(1)
			tabs.SelectIndex(1)
		}
		if len(versions) != 0 || changelogEntry.Text != "" || sysVerEntry.Text != "" || installerSysVerEntry.Text != "" || pluginSysVerEntry.Text != "" || pathEntry.Text != "" || pluginPathEntry.Text != "" || ueVerEntry.Text != "" || pluginUeVerEntry.Text != "" {
			dialog.ShowConfirm("Prepare an update for "+system.SystemId+"?", "Switching clears the current source selection, release notes and version fields.", func(ok bool) {
				if ok {
					open()
				}
			}, win)
			return
		}
		open()
	}
	browser := &releaseBrowser{app: g, win: win, log: appendStatus, edit: editRelease, build: openBuilder}
	g.releaseBrowser = browser
	manage := container.NewTabItemWithIcon("Manage releases", theme.FolderOpenIcon(), browser.view())
	tabs = container.NewAppTabs(
		container.NewTabItemWithIcon("Deliver files", theme.UploadIcon(), g.buildDeliveryPanel(win, appendStatus, false)),
		container.NewTabItemWithIcon("Updates", theme.ViewRefreshIcon(), updateTabs),
		container.NewTabItemWithIcon("Example installers", theme.StorageIcon(), container.NewVScroll(g.buildExamplePublisherPanel(win, appendStatus))),
		manage)
	prepare := widget.NewButtonWithIcon("Prepare Plugin for Publishing", theme.DocumentCreateIcon(), openPrepare)
	header := container.NewBorder(nil, nil, nil, prepare, container.NewHBox(releaseTitle("Publisher"), newGTLabel("YubiKey  ·  PIV")))
	surface := publisherSurface(container.NewPadded(container.NewBorder(header, nil, nil, nil, tabs)))
	tabs.OnSelected = func(tab *container.TabItem) {
		if tab == manage {
			browser.open()
		}
		surface.Refresh()
	}
	updateTabs.OnSelected = func(*container.TabItem) { surface.Refresh() }
	return surface
}

// promptVersionAndRebuild asks the user whether to update version strings in
// build.sh and winres.json and rebuild the installer before publishing.
// crossWindows controls whether --cross-windows is passed to build.sh.
// onDone is called when either the rebuild finishes or the user declines.
func (g *GUIApp) promptVersionAndRebuild(win fyne.Window, rawVer string, srcDir string, crossWindows bool, onDone func(), appendStatus func(string, ...any)) {
	// Normalise: strip leading v for build.sh (build.sh doesn't want the v)
	cleanVer := strings.TrimPrefix(rawVer, "v")
	if cleanVer == "" {
		// No version specified – go straight to publishing.
		onDone()
		return
	}

	// Show a SINGLE dialog with two inline buttons.
	// Previously two dialogs were shown back-to-back with an immediate dismissModal()
	// in between. dismissModal() schedules a 300 ms clear of g.modalLayer — that
	// delayed wipe destroyed the second dialog, causing the "vanishes instantly" bug.
	yesBtn := newAccentButton("Update & Rebuild", accentUpdate, func() {
		g.dismissModal()
		g.rebuildInstallerWithVersion(win, cleanVer, srcDir, crossWindows, onDone, appendStatus)
	})
	skipBtn := widget.NewButton("Skip Rebuild", func() {
		g.dismissModal()
		onDone()
	})
	skipBtn.Importance = widget.LowImportance

	body := container.NewVBox(
		widget.NewLabel("Version "+rawVer+" detected. Patch build.sh + winres.json\nand rebuild the installer before publishing?"),
		widget.NewSeparator(),
		container.NewHBox(layout.NewSpacer(), skipBtn, yesBtn),
	)
	g.showAnimatedCustomDialog("Rebuild Installer?", body, 520, 185, "Cancel", func() {
		g.dismissModal()
	})
}

// rebuildInstallerWithVersion patches version strings and runs ./build.sh --clean.
// When crossWindows is true, --cross-windows is also passed so the build produces
// both gorgeous-installer (Linux) and gorgeous-installer.exe (Windows) in build/.
func (g *GUIApp) rebuildInstallerWithVersion(win fyne.Window, cleanVer string, srcDir string, crossWindows bool, onDone func(), appendStatus func(string, ...any)) {
	statusLbl := widget.NewLabel("Patching version strings...")
	statusLbl.Wrapping = fyne.TextWrapWord
	progBar := widget.NewProgressBarInfinite()
	content := container.NewVBox(statusLbl, progBar)
	progress := dialog.NewCustom("Building Installer", "Hide", content, win)
	progress.Show()

	updateLbl := func(msg string) {
		appendStatus("%s", msg)
		fyne.Do(func() { statusLbl.SetText(msg) })
	}

	go func() {
		// Resolve srcDir to an absolute path immediately.
		// installerPathEntry may contain a relative path ("." or "..") which
		// is interpreted relative to the binary's working directory at launch
		// time — not necessarily where build.sh lives. Absolute resolution
		// ensures all subsequent filepath.Join and cmd.Dir calls are correct.
		absSrcDir, err := filepath.Abs(srcDir)
		if err != nil {
			updateLbl("Error resolving source directory: " + err.Error())
			fyne.Do(func() { progress.Hide() })
			return
		}
		srcDir = absSrcDir
		updateLbl("Source dir: " + srcDir)

		// --- 1. Patch build.sh ---
		buildShPath := filepath.Join(srcDir, "build.sh")
		if data, err := os.ReadFile(buildShPath); err == nil {
			re := regexp.MustCompile(`(?m)^VERSION="[^"]*"`)
			patched := re.ReplaceAllString(string(data), `VERSION="`+cleanVer+`"`)
			if err := os.WriteFile(buildShPath, []byte(patched), 0755); err != nil {
				updateLbl("Warning: could not patch build.sh: " + err.Error())
			} else {
				updateLbl("Patched build.sh version to " + cleanVer)
			}
		} else {
			updateLbl("Warning: could not read build.sh: " + err.Error())
		}

		// --- 2. Patch winres.json ---
		// winres.json uses a 4-part version string like "1.0.0.0"
		winresPath := filepath.Join(srcDir, "winres.json")
		if data, err := os.ReadFile(winresPath); err == nil {
			patched, err := patchPublisherWinresVersion(data, cleanVer)
			if err != nil {
				updateLbl("Cannot update Windows resource version: " + err.Error())
				fyne.Do(func() { progress.Hide() })
				return
			}
			if err := os.WriteFile(winresPath, patched, 0644); err != nil {
				updateLbl("Warning: could not patch winres.json: " + err.Error())
			} else {
				updateLbl("Patched winres.json version to " + cleanVer)
			}
		} else {
			updateLbl("Warning: could not read winres.json (skipping): " + err.Error())
		}

		// --- 3. Run build ---
		updateLbl("Building installer for " + runtime.GOOS + "...")
		cmd := publisherBuildCommand(srcDir, runtime.GOOS, true, crossWindows)
		if err := runPublisherBuild(cmd, func(format string, args ...any) { updateLbl(fmt.Sprintf(format, args...)) }); err != nil {
			updateLbl("Build failed: " + err.Error())
			fyne.Do(func() { progress.Hide() })
			return
		}
		updateLbl("Build succeeded.")
		fyne.Do(func() {
			progress.Hide()
			onDone() // run on main thread so runPublish() can safely create Fyne widgets
		})
	}()
}

package installer

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gorgeous-installer/internal/config"
	"gorgeous-installer/internal/safepath"
)

// Explicit instruction archives retain their existing operation semantics.
// A verified Publisher ZIP can also describe a hybrid pack without instructions.
func updateManifest(root, target, engine string, verified bool) (UpdateManifest, error) {
	var cfg config.Config
	var manifest UpdateManifest
	if !safepath.PluginName(target) {
		return manifest, errors.New("invalid plugin target")
	}
	data, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return manifest, fmt.Errorf("invalid update config: %w", err)
		}
		if cfg.PluginName != "" && cfg.PluginName != target {
			return manifest, errors.New("update config does not match the selected plugin")
		}
	} else if !os.IsNotExist(err) {
		return manifest, err
	}

	data, err = os.ReadFile(filepath.Join(root, "UpdateInstructions.json"))
	if os.IsNotExist(err) && verified {
		return publishedPackManifest(root, target, engine, cfg)
	}
	if err != nil {
		return manifest, fmt.Errorf("failed to read UpdateInstructions.json: %w", err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("invalid UpdateInstructions.json: %w", err)
	}
	if manifest.PluginName == "" {
		manifest.PluginName = cfg.PluginName
	}
	if manifest.PluginName != target {
		return manifest, errors.New("update manifest does not match the selected plugin")
	}
	return manifest, nil
}

func publishedPackManifest(root, target, engine string, cfg config.Config) (UpdateManifest, error) {
	manifest := UpdateManifest{PluginName: target, Version: engine}
	if cfg.PackType != "hybrid" || cfg.PluginName != target || cfg.InstallPath != "" || cfg.PackName == "" || strings.ContainsAny(cfg.PackName, "/\\:") {
		return manifest, errors.New("expected a Publisher hybrid ZIP for the selected plugin")
	}
	var exact, universal string
	for _, v := range cfg.AvailableVersions {
		// A multi-engine export contains a summary row with path "packs".
		// It is never a payload. Installing it would nest every UE version.
		if v.Version == "Universal" && v.Path == "packs" && len(v.SupportedVersions) != 0 {
			continue
		}
		if v.Version == "" || strings.ContainsAny(v.Version, "/\\:") || v.Path != "packs/"+cfg.PackName+"-"+v.Version || len(v.SupportedVersions) != 0 {
			return manifest, errors.New("invalid Publisher pack mapping")
		}
		switch v.Version {
		case engine:
			if exact != "" {
				return manifest, errors.New("ambiguous engine pack")
			}
			exact = v.Path
		case "Universal":
			if universal != "" {
				return manifest, errors.New("ambiguous universal pack")
			}
			universal = v.Path
		}
	}
	selected := exact
	if selected == "" {
		selected = universal
	}
	if selected == "" {
		return manifest, fmt.Errorf("no Publisher update for UE %s", engine)
	}
	pack, err := safepath.Inside(root, selected)
	if err != nil {
		return manifest, err
	}
	err = filepath.WalkDir(pack, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(pack, path)
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() || (strings.EqualFold(filepath.Ext(rel), ".uplugin") && rel != target+".uplugin") {
			return fmt.Errorf("invalid update entry %q for %s", rel, target)
		}
		manifest.Instructions = append(manifest.Instructions, UpdateInstruction{
			Action: "UPDATE", Target: rel, Source: filepath.Join(selected, rel),
		})
		return nil
	})
	if err != nil {
		return manifest, err
	}
	if len(manifest.Instructions) == 0 {
		return manifest, errors.New("empty Publisher update")
	}
	return manifest, nil
}

// Remove only the consumed helper file. Manual downloads, replacement files,
// unrelated siblings, failed updates and other projects remain untouched.
func cleanupUpdateArchive(projectPath, zipPath string, consumed os.FileInfo) {
	if projectPath == "" || consumed == nil || !consumed.Mode().IsRegular() {
		return
	}
	if strings.EqualFold(filepath.Ext(projectPath), ".uproject") {
		projectPath = filepath.Dir(projectPath)
	}
	archive, err := filepath.Abs(zipPath)
	if err != nil || filepath.Base(archive) != "payload.zip" {
		return
	}
	id := filepath.Base(filepath.Dir(archive))
	if raw, err := hex.DecodeString(id); err != nil || len(raw) != 16 {
		return
	}
	dir := filepath.Join("Saved", "Temp", "GorgeousUpdates", id)
	rel := filepath.Join(dir, "payload.zip")
	expected, err := safepath.Inside(projectPath, rel)
	if err != nil || expected != archive {
		return
	}
	project, err := os.OpenRoot(projectPath)
	if err != nil {
		return
	}
	defer project.Close()
	current, err := project.Lstat(rel)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(consumed, current) || current.Size() != consumed.Size() || !current.ModTime().Equal(consumed.ModTime()) {
		return
	}
	if project.Remove(rel) == nil {
		if info, err := project.Lstat(dir); err == nil && info.IsDir() {
			_ = project.Remove(dir) // Remove fails for a non-empty directory.
		}
	}
}

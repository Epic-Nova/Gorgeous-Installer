package integrationpack

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"gorgeous-installer/internal/safepath"
	"gorgeous-installer/internal/unreal"
)

func packagePayload(source fs.FS, m Manifest) (payload, error) {
	markers := 0
	for _, root := range m.PayloadPaths {
		file := path.Join(root, sourceManifest)
		packed, err := readManifest(source, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !reflect.DeepEqual(packed, m) {
			return payload{}, fmt.Errorf("metadata differs in %s", file)
		}
		markers++
	}
	if markers != 1 {
		return payload{}, fmt.Errorf("expected one installed pack manifest, found %d", markers)
	}
	list, err := m.files(source)
	return payload{m, source, list}, err
}

type change struct {
	root   string
	p      payload
	remove bool
}

// Run validates the archive and engine, resolves each real project plugin, and
// applies all missing systems and the extension in a single transaction.
func Run(file, project, owner, action string) error {
	if !slices.Contains([]string{"check", "install", "reinstall", "remove"}, action) {
		return fmt.Errorf("unknown integration action %q", action)
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > 50000 {
		return fmt.Errorf("too many integration archive entries")
	}
	var total uint64
	seen := map[string]bool{}
	for _, entry := range z.File {
		key := strings.ToLower(entry.Name)
		if !fs.ValidPath(entry.Name) || strings.Contains(entry.Name, "\\") || !entry.Mode().IsRegular() || seen[key] || entry.UncompressedSize64 > 1<<29-total {
			return fmt.Errorf("invalid integration archive entry %s", entry.Name)
		}
		total += entry.UncompressedSize64
		seen[key] = true
	}
	m, err := readManifest(z, "IntegrationPack.json")
	if err != nil {
		return err
	}
	if err = m.validate(owner, true); err != nil {
		return err
	}
	source, err := fs.Sub(z, "payload")
	if err != nil {
		return err
	}
	pack, err := packagePayload(source, m)
	if err != nil {
		return fmt.Errorf("%s payload: %w", m.ID, err)
	}
	project, err = filepath.Abs(project)
	if err != nil {
		return err
	}
	engine, _, err := unreal.GetExampleEngineVersion(project)
	if err != nil {
		return err
	}
	if !slices.Contains(m.SupportedEngineVersions, engine) && action != "remove" {
		return fmt.Errorf("%s does not support UE %s", m.ID, engine)
	}
	if strings.EqualFold(filepath.Ext(project), ".uproject") {
		project = filepath.Dir(project)
	}
	root, err := unreal.LocatePluginByName(project, "", owner)
	if err != nil {
		return err
	}
	var changes []change
	var requirementErrors []error
	if action != "remove" {
		for _, req := range m.Requirements {
			c, err := resolveRequirement(z, project, req, action == "check")
			if err != nil {
				requirementErrors = append(requirementErrors, fmt.Errorf("%s (minimum %q): %w", req.SystemID, req.MinimumVersion, err))
				continue
			}
			if c != nil {
				changes = append(changes, *c)
			}
		}
		if err := errors.Join(requirementErrors...); err != nil {
			return fmt.Errorf("%s requirements: %w", m.ID, err)
		}
	}
	changes = append(changes, change{root, pack, action == "remove"})
	return apply(project, changes, action)
}

func resolveRequirement(z fs.FS, project string, req Requirement, check bool) (*change, error) {
	root, err := unreal.LocatePluginByName(project, "", req.PluginName)
	if err != nil {
		return nil, err
	}
	marker := path.Join(systemPublic(req.PluginName, req.SystemID), sourceManifest)
	if _, err := safepath.Inside(root, marker); err != nil {
		return nil, err
	}
	local, localErr := loadPayload(os.DirFS(root), marker, req.PluginName, false)
	if localErr == nil && req.accepts(local.manifest) {
		return nil, nil
	}
	if localErr == nil {
		return nil, fmt.Errorf("incompatible installed %s version %s", local.manifest.ID, local.manifest.Version)
	}
	if check {
		return nil, localErr
	}
	source, err := fs.Sub(z, "requirements/"+req.SystemID)
	if err != nil {
		return nil, err
	}
	dep, err := loadPayload(source, marker, req.PluginName, false)
	if err != nil {
		return nil, fmt.Errorf("missing from project (%v) and unavailable in archive (%v)", localErr, err)
	}
	if !req.accepts(dep.manifest) {
		return nil, fmt.Errorf("incompatible bundled version %s", dep.manifest.Version)
	}
	return &change{root, dep, false}, nil
}

// A local receipt records the exact files previously installed, so a newer
// package can safely retire renamed files. Development checkouts can be removed
// against the matching archive even when they predate receipts.
type receipt map[string][]string

func readReceipt(root string) (receipt, error) {
	value := receipt{}
	data, err := os.ReadFile(root)
	if errors.Is(err, fs.ErrNotExist) {
		return value, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(data, &value)
	return value, err
}

func inspect(c change, known []string, action string, dependency bool) (bool, error) {
	tracked := map[string]bool{}
	for _, f := range c.p.files {
		tracked[f] = true
	}
	earlier := map[string]bool{}
	for _, f := range known {
		earlier[f] = true
	}
	matched := 0
	stale := false
	for _, dir := range c.p.manifest.PayloadPaths {
		target, err := safepath.Inside(c.root, dir)
		if err != nil {
			return false, err
		}
		if _, err = os.Stat(target); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return false, err
		}
		err = fs.WalkDir(os.DirFS(c.root), dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("non-regular file in %s", name)
			}
			if !tracked[name] {
				if earlier[name] {
					stale = true
					return nil
				}
				return fmt.Errorf("unowned file in pack directory: %s", name)
			}
			dst, err := safepath.Inside(c.root, name)
			if err != nil {
				return err
			}
			existing, err := os.ReadFile(dst)
			if err != nil {
				return err
			}
			expected, err := fs.ReadFile(c.p.source, name)
			if err != nil {
				return err
			}
			if bytes.Equal(existing, expected) {
				matched++
				return nil
			}
			if dependency || action != "reinstall" {
				return fmt.Errorf("different local file %s", name)
			}
			return nil
		})
		if err != nil {
			return false, err
		}
	}
	if action == "check" && matched != len(c.p.files) {
		return false, fmt.Errorf("missing files in %s: %d of %d present", c.p.manifest.ID, matched, len(c.p.files))
	}
	return matched == len(c.p.files) && !stale, nil
}

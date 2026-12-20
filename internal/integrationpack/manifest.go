// Package integrationpack packages removable plugin extensions and their system prerequisites.
package integrationpack

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"gorgeous-installer/internal/safepath"
	"gorgeous-installer/internal/updater"
)

const Kind = "integration-pack"
const sourceManifest = "SystemManifest.json"

type Requirement struct {
	SystemID       string `json:"SystemId"`
	PluginName     string
	MinimumVersion string `json:",omitempty"`
}

type Manifest struct {
	PackType                               string `json:",omitempty"`
	ID                                     string `json:"SystemId"`
	Name, Description, PluginName, Version string
	ExtendsSystemIDs                       []string `json:"ExtendsSystemIds"`
	Requirements                           []Requirement
	SupportedEngineVersions                []string
	PayloadPaths                           []string
}

func readManifest(source fs.FS, name string) (Manifest, error) {
	var m Manifest
	data, err := fs.ReadFile(source, name)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(data, &m)
	return m, err
}

func (m Manifest) validate(owner string, integration bool) error {
	if !safepath.PluginName(m.ID) || !safepath.PluginName(owner) || m.Version == "" || len(m.PayloadPaths) == 0 {
		return fmt.Errorf("incomplete manifest for %q", m.ID)
	}
	if integration {
		if m.PackType != Kind || m.PluginName != owner || m.Name == "" || m.Description == "" || len(m.SupportedEngineVersions) == 0 || len(m.ExtendsSystemIDs) == 0 {
			return fmt.Errorf("invalid integration metadata for %s", m.ID)
		}
		seen := map[string]bool{}
		for _, req := range m.Requirements {
			k := strings.ToLower(req.SystemID)
			_, validMinimum := updater.CompareReleaseVersions(req.MinimumVersion, req.MinimumVersion)
			if seen[k] || strings.EqualFold(req.SystemID, m.ID) || !safepath.PluginName(req.SystemID) || !safepath.PluginName(req.PluginName) || (req.MinimumVersion != "" && !validMinimum) {
				return fmt.Errorf("invalid requirement %q on %s", req.SystemID, m.ID)
			}
			seen[k] = true
		}
		for _, id := range m.ExtendsSystemIDs {
			if !safepath.PluginName(id) || strings.EqualFold(id, m.ID) {
				return fmt.Errorf("invalid extension target %q", id)
			}
		}
	} else if m.PackType != "" && m.PackType != "system" {
		return fmt.Errorf("%s is not a system payload", m.ID)
	}
	seenRoots := map[string]bool{}
	for _, root := range m.PayloadPaths {
		parts := strings.Split(root, "/")
		allowed := false
		if integration && len(parts) >= 4 {
			module := owner + "SystemIntegrations"
			folder := strings.Join(parts[2:len(parts)-1], "/")
			allowed = parts[0] == "Source" && (parts[1] == module || parts[1] == module+"Editor") &&
				slices.Contains([]string{"Public", "Private/SourceFiles", "Private/UnitTests"}, folder) && slices.Contains(m.ExtendsSystemIDs, parts[len(parts)-1])
		} else if !integration {
			allowed = root == "Content/Systems/"+m.ID || root == systemPublic(owner, m.ID) || root == "Source/"+owner+"Runtime/Private/SourceFiles/GeneralSystems/"+m.ID
			if len(parts) == 5 && parts[0] == "Source" && parts[1] == owner+"Editor" && parts[3] == "SharedTests" {
				ext := path.Ext(parts[4])
				allowed = safepath.PluginName(strings.TrimSuffix(parts[4], ext)) && ((parts[2] == "Public" && ext == ".h") || (parts[2] == "Private" && ext == ".cpp"))
			}
		}
		if !allowed || seenRoots[strings.ToLower(root)] {
			return fmt.Errorf("invalid owned payload directory %q", root)
		}
		seenRoots[strings.ToLower(root)] = true
	}
	return nil
}

func systemPublic(owner, id string) string {
	return "Source/" + owner + "Runtime/Public/GeneralSystems/" + id
}

func (req Requirement) accepts(m Manifest) bool {
	if m.ID != req.SystemID {
		return false
	}
	if req.MinimumVersion == "" {
		return true
	}
	order, valid := updater.CompareReleaseVersions(m.Version, req.MinimumVersion)
	return valid && order >= 0
}

// Inspect the source directories as well as the marker. Older installers could
// regenerate a lone SystemManifest.json for an otherwise absent system.
func (m Manifest) files(source fs.FS) ([]string, error) {
	var files []string
	for _, root := range m.PayloadPaths {
		count := 0
		err := fs.WalkDir(source, root, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() || !fs.ValidPath(name) || strings.Contains(name, "\\") {
				return fmt.Errorf("invalid source %q", name)
			}
			files = append(files, name)
			if path.Base(name) != sourceManifest {
				count++
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, fmt.Errorf("empty payload directory %s", root)
		}
	}
	return files, nil
}

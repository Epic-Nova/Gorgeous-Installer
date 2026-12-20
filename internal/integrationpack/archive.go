package integrationpack

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gorgeous-installer/internal/safepath"
	"gorgeous-installer/internal/unreal"
)

type payload struct {
	manifest Manifest
	source   fs.FS
	files    []string
}

type archivePart struct {
	prefix, root string
	p            payload
}

// Preview reads the metadata shown for a local archive before the user selects
// a project and approves an operation. Run performs full payload validation.
func Preview(file string) (Manifest, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return Manifest{}, err
	}
	defer z.Close()
	info, err := fs.Stat(z, "IntegrationPack.json")
	if err != nil {
		return Manifest{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return Manifest{}, fmt.Errorf("invalid IntegrationPack.json")
	}
	m, err := readManifest(z, "IntegrationPack.json")
	if err != nil {
		return Manifest{}, err
	}
	return m, m.validate(m.PluginName, true)
}

func loadPayload(source fs.FS, marker, owner string, integration bool) (payload, error) {
	m, err := readManifest(source, marker)
	if err != nil {
		return payload{}, err
	}
	if err = m.validate(owner, integration); err != nil {
		return payload{}, err
	}
	list, err := m.files(source)
	return payload{m, source, list}, err
}

func pluginRoot(marker, owner string) (string, error) {
	dir, err := filepath.Abs(filepath.Dir(marker))
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, owner+".uplugin")); err == nil && info.Mode().IsRegular() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find owner %s.uplugin above %s", owner, marker)
		}
		dir = parent
	}
}

func addFile(out *zip.Writer, name string, source fs.FS, file string) error {
	in, err := source.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	entry, err := out.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, in)
	return err
}

// Build creates one offline ZIP. The default includes the source payloads of its
// declared system requirements from sibling project plugins.
func Build(marker, output string, includeRequirements bool) (string, error) {
	marker, err := filepath.Abs(marker)
	if err != nil {
		return "", err
	}
	name := filepath.Base(marker)
	if name != sourceManifest {
		return "", fmt.Errorf("select a %s", sourceManifest)
	}
	m, err := readManifest(os.DirFS(filepath.Dir(marker)), name)
	if err != nil {
		return "", err
	}
	if err = m.validate(m.PluginName, true); err != nil {
		return "", err
	}
	root, err := pluginRoot(marker, m.PluginName)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, marker)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if !m.owns(rel) {
		return "", fmt.Errorf("manifest is outside its owned payload directories")
	}
	source := os.DirFS(root)
	integration, err := loadPayload(source, rel, m.PluginName, true)
	if err != nil {
		return "", err
	}
	packs := []archivePart{{"payload", root, integration}}
	if includeRequirements {
		project := root
		for !strings.EqualFold(filepath.Base(project), "Plugins") && filepath.Dir(project) != project {
			project = filepath.Dir(project)
		}
		if !strings.EqualFold(filepath.Base(project), "Plugins") && len(m.Requirements) > 0 {
			return "", fmt.Errorf("could not find a project Plugins directory from %s", root)
		}
		for _, req := range m.Requirements {
			// Use descriptor-based lookup so plugins under category subdirectories work too.
			dep, err := unreal.LocatePluginByName(filepath.Dir(project), "", req.PluginName)
			if err != nil {
				return "", err
			}
			marker := path.Join(systemPublic(req.PluginName, req.SystemID), sourceManifest)
			p, err := loadPayload(os.DirFS(dep), marker, req.PluginName, false)
			if err != nil {
				return "", fmt.Errorf("requirement %s: %w", req.SystemID, err)
			}
			if !req.accepts(p.manifest) {
				return "", fmt.Errorf("requirement %s version %s does not satisfy minimum %s", req.SystemID, p.manifest.Version, req.MinimumVersion)
			}
			packs = append(packs, archivePart{"requirements/" + req.SystemID, dep, p})
		}
	}
	if err = os.MkdirAll(output, 0755); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(output, ".integration-pack-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() { temp.Close(); os.Remove(temp.Name()) }()
	out := zip.NewWriter(temp)
	if err = addFile(out, "IntegrationPack.json", source, rel); err != nil {
		return "", err
	}
	for _, pack := range packs {
		for _, file := range pack.p.files {
			if _, err := safepath.Inside(pack.root, file); err != nil {
				return "", err
			}
			if err := addFile(out, path.Join(pack.prefix, file), pack.p.source, file); err != nil {
				return "", err
			}
		}
	}
	if err = errors.Join(out.Close(), temp.Close()); err != nil {
		return "", err
	}
	file := filepath.Join(output, m.ID+".zip")
	if err = os.Rename(temp.Name(), file); err != nil {
		return "", err
	}
	return file, nil
}

func (m Manifest) owns(name string) bool {
	for _, root := range m.PayloadPaths {
		if len(name) > len(root) && name[:len(root)+1] == root+"/" {
			return true
		}
	}
	return false
}

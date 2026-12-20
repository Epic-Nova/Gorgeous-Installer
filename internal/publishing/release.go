package publishing

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Release struct {
	Slug      string     `json:"slug"`
	Name      string     `json:"name"`
	Commit    string     `json:"commit,omitempty"`
	Artifacts []Artifact `json:"artifacts"`
}
type Artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Kind   string `json:"kind"`
}

// PublicKind bridges the build manifest and the upload/registry vocabulary.
// A generic example may be narrowed by an explicit example type selection.
func (a Artifact) PublicKind(filter string) string {
	switch a.Kind {
	case "plugin":
		return "encrypted-plugin"
	case "example":
		switch filter {
		case "content-example", "project-example", "game-feature-example":
			return filter
		}
	}
	return a.Kind
}

func encryptedPlugin(file string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	found := false
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Flags&1 == 0 || f.Method != 99 {
			return fmt.Errorf("plugin ZIP must encrypt every entry with AES: %s", file)
		}
		if strings.HasSuffix(f.Name, ".uplugin") {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("plugin descriptor missing in %s", file)
	}
	return nil
}
func inspect(root, rel, kind string) (Artifact, error) {
	a := Artifact{Path: rel, Kind: kind}
	switch kind {
	case "plugin", "encrypted-plugin", "demo", "example", "content-example", "project-example", "game-feature-example":
	default:
		return a, fmt.Errorf("unknown artifact type %q", kind)
	}
	if !filepath.IsLocal(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel || strings.ContainsAny(rel, "\\:") {
		return a, fmt.Errorf("invalid artifact path %q", rel)
	}
	if !allowedProduct(strings.TrimSuffix(rel, ".sha256")) {
		return a, fmt.Errorf("unsupported artifact %s", rel)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return a, err
	}
	defer dir.Close()
	file, err := dir.Open(rel)
	if err != nil {
		return a, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return a, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return a, fmt.Errorf("empty or invalid artifact: %s", rel)
	}
	if a.PublicKind("") == "encrypted-plugin" && !strings.HasSuffix(rel, ".sha256") {
		if err := encryptedPlugin(filepath.Join(root, rel)); err != nil {
			return a, err
		}
	}
	h := sha256.New()
	a.Size, err = io.Copy(h, file)
	a.SHA256 = hex.EncodeToString(h.Sum(nil))
	return a, err
}
func allowedProduct(p string) bool {
	s := strings.ToLower(p)
	return strings.HasSuffix(s, ".zip") || strings.HasSuffix(s, ".tar.gz") || strings.HasSuffix(s, ".exe")
}

func LoadRelease(path string) (Release, error) {
	var r Release
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if len(r.Artifacts) == 0 || !validName(r.Slug) || !validName(r.Name) {
		return r, fmt.Errorf("invalid release manifest")
	}
	seen := map[string]string{}
	for _, a := range r.Artifacts {
		key := strings.ToLower(filepath.Base(a.Path))
		if _, exists := seen[key]; exists {
			return r, fmt.Errorf("duplicate artifact filename %s", key)
		}
		seen[key] = a.PublicKind("")
		actual, e := inspect(filepath.Dir(path), a.Path, a.Kind)
		if e != nil {
			return r, e
		}
		if actual != a {
			return r, fmt.Errorf("artifact changed: %s", a.Path)
		}
	}
	for key := range seen {
		name := strings.TrimSuffix(key, ".sha256")
		if seen[name] == "" || seen[name+".sha256"] == "" {
			return r, fmt.Errorf("missing file or sidecar: %s", name)
		}
		if seen[name] != seen[name+".sha256"] {
			return r, fmt.Errorf("mismatched release kinds for %s and its checksum", name)
		}
	}
	return r, nil
}
func (r *Release) record(root, path, kind string) error {
	if err := checksum(path); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	for _, suffix := range []string{"", ".sha256"} {
		a, e := inspect(root, filepath.ToSlash(rel)+suffix, kind)
		if e != nil {
			return e
		}
		for _, prev := range r.Artifacts {
			if strings.EqualFold(filepath.Base(prev.Path), filepath.Base(a.Path)) {
				return fmt.Errorf("duplicate output %s", a.Path)
			}
		}
		r.Artifacts = append(r.Artifacts, a)
	}
	return nil
}
func (r Release) save(root string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	t, err := os.CreateTemp(root, ".release-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(append(b, '\n'))
	closeErr := t.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(t.Name(), filepath.Join(root, "release.json"))
}

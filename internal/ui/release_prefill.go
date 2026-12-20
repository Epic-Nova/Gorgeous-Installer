//go:build cgo

package ui

/*
#ifdef _WIN32
#include <windows.h>
static int releaseLocalDrive(char letter) {
    WCHAR root[] = {letter, ':', '\\', 0};
    UINT type = GetDriveTypeW(root);
    return type == DRIVE_FIXED || type == DRIVE_REMOVABLE || type == DRIVE_RAMDISK;
}
#else
static int releaseLocalDrive(char letter) { return 1; }
#endif
*/
import "C"

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publishing"
	"gorgeous-installer/internal/safepath"
)

// Only the locally selected manifest may supply paths. Reject UNC and device
// names, mapped network drives and symlink ancestors before opening the file.
func localReleaseManifest(name string) (publishing.Release, string, bool) {
	const limit = 1 << 20
	var release publishing.Release
	if !filepath.IsAbs(name) || filepath.Base(name) != "release.json" || strings.HasPrefix(filepath.ToSlash(name), "//") {
		return release, "", false
	}
	volume := filepath.VolumeName(name)
	if volume != "" && (len(volume) != 2 || volume[1] != ':' || C.releaseLocalDrive(C.char(volume[0])) == 0) {
		return release, "", false
	}
	rel := strings.TrimPrefix(filepath.ToSlash(name[len(volume):]), "/")
	if !fs.ValidPath(rel) || strings.Contains(rel, "\\") {
		return release, "", false
	}
	full, err := safepath.Inside(volume+string(filepath.Separator), rel)
	if err != nil {
		return release, "", false
	}
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return release, "", false
	}
	file, err := os.Open(full)
	if err != nil {
		return release, "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &release) != nil {
		return release, "", false
	}
	return release, filepath.Dir(full), true
}

// releaseLocalFiles suggests a complete local selection for the browser.
// Updates can change the bytes of a published file. Preview paths still checks
// the actual payloads, adjacent SHA-256 files and plugin encryption.
func releaseLocalFiles(manifestPath string, target api.StoredRelease) string {
	if target.Scope != "public-demo" || target.PackID != "" || api.ReleaseScope(target.Kind) != target.Scope || len(target.Artifacts) == 0 || len(target.Artifacts) > 64 {
		return ""
	}
	upload := api.ReleaseAction{Scope: target.Scope, Kind: target.Kind, Plugin: target.Plugin}.Upload()
	if upload.Plugin != target.Plugin {
		return ""
	}
	wanted := make(map[string]bool, len(target.Artifacts))
	for _, a := range target.Artifacts {
		key, err := api.ReleaseUploadKey(upload, a.Name)
		if err != nil || a.Key != "" && a.Key != key || wanted[a.Name] {
			return ""
		}
		wanted[a.Name] = true
	}
	release, dir, ok := localReleaseManifest(manifestPath)
	if !ok || (api.ReleaseAction{Scope: target.Scope, Plugin: release.Slug}).Upload().Plugin != target.Plugin {
		return ""
	}
	byName := make(map[string]publishing.Artifact)
	for _, a := range release.Artifacts {
		if !fs.ValidPath(a.Path) || strings.ContainsAny(a.Path, "\\:\r\n\x00") {
			return ""
		}
		name := strings.ToLower(path.Base(a.Path))
		if _, exists := byName[name]; exists {
			return ""
		}
		byName[name] = a
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	var files []string
	for _, selected := range target.Artifacts {
		name := selected.Name
		if payload, sidecar := strings.CutSuffix(name, ".sha256"); sidecar {
			if !wanted[payload] {
				return ""
			}
			continue
		}
		local := byName[strings.ToLower(name)]
		if path.Base(local.Path) != name {
			return ""
		}
		for _, suffix := range []string{"", ".sha256"} {
			a := byName[strings.ToLower(name+suffix)]
			if a.Path != local.Path+suffix || a.PublicKind(target.Kind) != target.Kind || a.Size < 1 || a.Size > 5_000_000_000 || suffix != "" && a.Size > 4096 {
				return ""
			}
			full, err := safepath.Inside(dir, a.Path)
			if err != nil {
				return ""
			}
			info, err := root.Lstat(filepath.FromSlash(a.Path))
			if err != nil || !info.Mode().IsRegular() || info.Size() != a.Size {
				return ""
			}
			if suffix == "" {
				files = append(files, full)
			}
		}
	}
	return strings.Join(files, "\n")
}

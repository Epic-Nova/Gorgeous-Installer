//go:build cgo

package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gorgeous-installer/internal/api"
)

const (
	allReleases    = "All"
	registrySource = "Registered"
	storageSource  = "S3 only"
	serviceSource  = "Update service"
	allTypes       = "All types"
)

type releaseEntryView struct {
	source          string
	record          api.StoredRelease
	file, companion api.StoredArtifact
	modified        string
	service         *api.SystemItem
}

func (r releaseEntryView) id() string {
	return strings.Join([]string{r.source, r.record.Plugin, r.record.Kind, r.record.PackID, r.record.Version, r.file.Key}, "\x00")
}

func (r releaseEntryView) group() string {
	switch r.record.Kind {
	case "demo":
		return "Demos"
	case "example", "project-example", "content-example", "game-feature-example":
		return "Examples"
	case "plugin-update", "encrypted-plugin":
		return "Plugins"
	case "installer-source", "installer-binary":
		return "Installer"
	case "integration-pack":
		return "Integrations"
	default:
		return "Systems"
	}
}

func (r releaseEntryView) matches(source, group, query string) bool {
	if source != allReleases && source != r.source || group != allTypes && group != r.group() {
		return false
	}
	if query == "" {
		return true
	}
	terms := strings.ToLower(strings.Join([]string{r.source, r.group(), r.file.Name, r.file.Key, r.file.SHA256, r.companion.Name,
		r.record.Kind, releaseKindLabel(r.record.Kind), r.record.Plugin, r.record.PackID, r.record.Version}, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(terms, word) {
			return false
		}
	}
	return true
}

func (r releaseEntryView) size() string {
	if r.file.Size == 0 {
		return ""
	}
	size := float64(r.file.Size)
	for _, u := range []string{"B", "KiB", "MiB", "GiB"} {
		if size < 1024 {
			if u == "B" {
				return fmt.Sprintf("%d B", r.file.Size)
			}
			return fmt.Sprintf("%.1f %s", size, u)
		}
		size /= 1024
	}
	return fmt.Sprintf("%d B", r.file.Size)
}

// A shared S3 key may belong to multiple versions. Preserve those registrations
// independently, and only collapse matching sidecars within the same record.
func releaseEntries(in api.ReleaseInventory, systems []api.SystemItem) []releaseEntryView {
	var rows []releaseEntryView
	public := make(map[string]api.PublicReleaseObject, len(in.Objects))
	used := map[string]bool{}
	for _, o := range in.Objects {
		public[o.Key] = o
	}
	for _, r := range in.Releases {
		files := map[string]api.StoredArtifact{}
		for _, f := range r.Artifacts {
			files[f.Key] = f
			used[f.Key] = true
		}
		for _, f := range r.Artifacts {
			if strings.HasSuffix(f.Key, ".sha256") && files[strings.TrimSuffix(f.Key, ".sha256")].Key != "" {
				continue
			}
			rows = append(rows, releaseEntryView{source: registrySource, record: r, file: f,
				companion: files[f.Key+".sha256"]})
		}
	}
	for _, o := range in.Objects {
		if used[o.Key] {
			continue
		}
		key := strings.TrimSuffix(o.Key, ".sha256")
		if key != o.Key && !used[key] && public[key].Key != "" {
			continue
		}
		target, err := o.Target()
		if err != nil {
			continue
		}
		entry := releaseEntryView{source: storageSource, record: target, file: target.Artifacts[0], modified: o.LastModified}
		if side, ok := public[o.Key+".sha256"]; ok && !used[side.Key] {
			if t, err := side.Target(); err == nil {
				entry.companion = t.Artifacts[0]
				entry.record.Artifacts = append(entry.record.Artifacts, entry.companion)
			}
		}
		rows = append(rows, entry)
	}
	for i := range systems {
		s := &systems[i]
		kind := "plugin-update"
		switch {
		case s.IsInstallerUpdate():
			kind = "installer-binary"
			if strings.HasSuffix(s.SystemId, "-Source") {
				kind = "installer-source"
			}
		case s.IsPackUpdate():
			kind = "system"
		}
		title := s.DisplayName
		if title == "" {
			title = s.SystemId
		}
		versions := s.Versions
		if len(versions) == 0 {
			versions = []api.SystemVersionItem{{Version: s.Version, ChecksumSha256: s.ChecksumSha256, IsMasterUpdate: s.Version != ""}}
		}
		for _, v := range versions {
			rows = append(rows, releaseEntryView{source: serviceSource, service: s,
				record: api.StoredRelease{Kind: kind, Plugin: s.SystemId, Version: v.Version, Current: v.IsMasterUpdate},
				file:   api.StoredArtifact{Name: title, SHA256: v.ChecksumSha256}})
		}
	}
	return rows
}

func sortReleaseEntries(rows []releaseEntryView, order string) {
	slices.SortStableFunc(rows, func(a, b releaseEntryView) int {
		switch order {
		case "Largest":
			if a.file.Size > b.file.Size {
				return -1
			}
			if a.file.Size < b.file.Size {
				return 1
			}
		case "Latest":
			ta, _ := time.Parse(time.RFC3339, a.modified)
			tb, _ := time.Parse(time.RFC3339, b.modified)
			if c := tb.Compare(ta); c != 0 {
				return c
			}
		}
		if c := strings.Compare(strings.ToLower(a.file.Name), strings.ToLower(b.file.Name)); c != 0 {
			return c
		}
		if a.record.Current != b.record.Current {
			if a.record.Current {
				return -1
			}
			return 1
		}
		return strings.Compare(a.id(), b.id())
	})
}

// A management response is authoritative for just the requested stream.
func (b *releaseBrowser) replaceStream(target api.ReleaseAction, versions []api.StoredRelease) {
	b.inventory.Releases = slices.DeleteFunc(b.inventory.Releases, func(r api.StoredRelease) bool {
		return r.Scope == target.Scope && r.Kind == target.Kind && r.Plugin == target.Plugin && r.PackID == target.PackID
	})
	b.inventory.Releases = append(b.inventory.Releases, versions...)
}

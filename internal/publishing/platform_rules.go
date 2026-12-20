package publishing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Profile spellings are independent of the SDKs installed on the current host.
var publicPlatforms = []string{"Windows", "Linux", "LinuxArm64", "Android", "Mac", "IOS", "TVOS", "VisionOS"}
var platformIdentifier = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{0,63}$")

// CanonicalPlatform accepts Unreal's extensible platform identifiers. A target
// must be a single identifier even when it comes from a local .uplugin file.
func CanonicalPlatform(name string) string {
	if !platformIdentifier.MatchString(name) {
		return ""
	}
	switch strings.ToLower(name) {
	case "win64":
		return "Windows"
	case "macos", "osx":
		return "Mac"
	}
	for _, p := range publicPlatforms {
		if strings.EqualFold(name, p) {
			return p
		}
	}
	return name
}

// UnrealPlatform translates a profile or descriptor name into a UAT target.
func UnrealPlatform(name string) string {
	p := CanonicalPlatform(name)
	if p == "Windows" {
		return "Win64"
	}
	return p
}

// Only the selected plugin and its own modules define its target choices.
// Entries under Plugins describe dependencies and must not filter this plugin.
type platformFilter struct {
	HasExplicitPlatforms                   bool
	PlatformAllowList, PlatformDenyList    []string
	WhitelistPlatforms, BlacklistPlatforms []string
}

type moduleRule struct {
	platformFilter
	Name, Type                                                   string
	TargetAllowList, TargetDenyList                              []string
	WhitelistTargets, BlacklistTargets                           []string
	TargetConfigurationAllowList, TargetConfigurationDenyList    []string
	WhitelistTargetConfigurations, BlacklistTargetConfigurations []string
}

type platformDescriptor struct {
	platformFilter
	SupportedTargetPlatforms []string
	Modules                  []moduleRule
	IsExtension              bool `json:"bIsPluginExtension"`
}

// PlatformRules represents UBT's merged view of a plugin. Its zero value has
// no descriptor restrictions, useful before a profile has selected a plugin.
type PlatformRules struct {
	descriptor platformDescriptor
	extensions []platformExtension
}

type platformExtension struct {
	file    string
	targets []string
}

func fallbackList(modern, deprecated []string) []string {
	if modern != nil {
		return modern
	}
	return deprecated
}

func normalizeTargets(names []string) error {
	for i, name := range names {
		p := CanonicalPlatform(name)
		if p == "" {
			return fmt.Errorf("invalid Unreal platform name %q", name)
		}
		names[i] = p
	}
	return nil
}

func (f *platformFilter) normalize() error {
	f.PlatformAllowList = fallbackList(f.PlatformAllowList, f.WhitelistPlatforms)
	f.PlatformDenyList = fallbackList(f.PlatformDenyList, f.BlacklistPlatforms)
	if err := normalizeTargets(f.PlatformAllowList); err != nil {
		return err
	}
	return normalizeTargets(f.PlatformDenyList)
}

// UBT accepts a UTF-8 BOM, trailing commas and (in newer engines) comments.
// Leave valid JSON alone. In other descriptors blank the extra tokens outside
// strings so a URL or escaped quote never changes and errors keep byte offsets.
func normalizeDescriptorJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if json.Valid(data) {
		return data
	}
	out := bytes.Clone(data)
	quoted, comma := false, -1
	var last byte
	for i := 0; i < len(data); i++ {
		c := data[i]
		if quoted {
			if c == '\\' {
				i++
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '"':
			quoted = true
		case '/':
			end := i + 2
			if bytes.HasPrefix(data[i:], []byte("//")) {
				for end < len(data) && data[end] != '\n' && data[end] != '\r' {
					end++
				}
			} else if bytes.HasPrefix(data[i:], []byte("/*")) {
				n := bytes.Index(data[end:], []byte("*/"))
				if n < 0 {
					return data
				}
				end += n + 2
			} else {
				return data
			}
			for j := i; j < end; j++ {
				out[j] = ' '
			}
			i = end - 1
			continue
		case '}', ']':
			if comma >= 0 {
				out[comma] = ' '
			}
		}
		comma = -1
		if c == ',' && last != '[' && last != '{' && last != ',' {
			comma = i
		}
		last = c
	}
	return out
}

func readPlatformDescriptor(path string) (*platformDescriptor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d *platformDescriptor
	if err := json.Unmarshal(normalizeDescriptorJSON(data), &d); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if d == nil {
		return nil, fmt.Errorf("expected a plugin descriptor in %s", path)
	}
	if err := normalizeTargets(d.SupportedTargetPlatforms); err != nil {
		return nil, fmt.Errorf("%s SupportedTargetPlatforms: %w", path, err)
	}
	if err := d.normalize(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range d.Modules {
		m := &d.Modules[i]
		if err := m.normalize(); err != nil {
			return nil, fmt.Errorf("%s module %s: %w", path, m.Name, err)
		}
		m.TargetAllowList = fallbackList(m.TargetAllowList, m.WhitelistTargets)
		m.TargetDenyList = fallbackList(m.TargetDenyList, m.BlacklistTargets)
		m.TargetConfigurationAllowList = fallbackList(m.TargetConfigurationAllowList, m.WhitelistTargetConfigurations)
		m.TargetConfigurationDenyList = fallbackList(m.TargetConfigurationDenyList, m.BlacklistTargetConfigurations)
	}
	return d, nil
}

// ReadPlatformRules does not execute build steps or resolve installed SDKs.
func ReadPlatformRules(pluginPath string) (PlatformRules, error) {
	if !strings.EqualFold(filepath.Ext(pluginPath), ".uplugin") {
		return PlatformRules{}, fmt.Errorf("select a .uplugin descriptor")
	}
	d, err := readPlatformDescriptor(pluginPath)
	if err != nil {
		return PlatformRules{}, err
	}
	if d.IsExtension {
		return PlatformRules{}, fmt.Errorf("%s is a platform extension, select its parent .uplugin", pluginPath)
	}
	r := PlatformRules{descriptor: *d}
	if err := r.loadExtensions(pluginPath); err != nil {
		return PlatformRules{}, err
	}
	return r, nil
}

// ExtensionFiles identifies dependencies that may live outside the plugin
// directory copied by UAT's BuildPlugin command.
func (r PlatformRules) ExtensionFiles() []string {
	var paths []string
	for _, extension := range r.extensions {
		paths = append(paths, extension.file)
	}
	return paths
}

// RequiredExtensions identifies targets for which copying the parent plugin
// alone would leave out part of the build.
func (r PlatformRules) RequiredExtensions(platform string) []string {
	p := CanonicalPlatform(platform)
	var paths []string
	for _, extension := range r.extensions {
		if hasRule(extension.targets, p) {
			paths = append(paths, extension.file)
		}
	}
	return paths
}

// A child suffix can designate a UBT platform group. Prefer the actual
// targets in the descriptor; fall back to group members for code-only
// extensions with no lists. Group names are not themselves build targets.
func (d platformDescriptor) extensionTargets(suffix string) []string {
	targets := slices.Clone(d.SupportedTargetPlatforms)
	for _, m := range d.Modules {
		targets = append(targets, m.PlatformAllowList...)
	}
	if len(targets) > 0 {
		return targets
	}
	switch strings.ToLower(suffix) {
	case "apple":
		return []string{"Mac", "IOS", "TVOS", "VisionOS"}
	case "ios":
		return []string{"IOS", "TVOS", "VisionOS"}
	case "unix", "linux":
		return []string{"Linux", "LinuxArm64"}
	case "desktop":
		return []string{"Windows", "Linux", "LinuxArm64", "Mac"}
	case "posixos":
		return []string{"Mac", "Linux", "LinuxArm64"}
	case "microsoft":
		return []string{"Windows"}
	case "30hz":
		return []string{"Android"}
	}
	return []string{CanonicalPlatform(suffix)}
}

func (r *PlatformRules) loadExtensions(plugin string) error {
	dir, file := filepath.Split(filepath.Clean(plugin))
	parent := strings.TrimSuffix(file, filepath.Ext(file))
	// Unreal searches <Project|Engine>/Platforms/<platform>/Plugins. Also
	// handle self-contained plugin sources with their own Platforms folder.
	roots := []string{filepath.Join(dir, "Platforms")}
	for next := filepath.Clean(dir); next != filepath.Dir(next); next = filepath.Dir(next) {
		if strings.EqualFold(filepath.Base(next), "Plugins") {
			roots = append(roots, filepath.Join(filepath.Dir(next), "Platforms"))
			break
		}
	}
	for i, root := range roots {
		info, err := os.Lstat(root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if path == root {
					return nil
				}
				switch entry.Name() {
				case "Binaries", "Content", "Intermediate", "Saved", "Source", "DerivedDataCache":
					return filepath.SkipDir
				}
				if strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				if i == 1 && filepath.Dir(filepath.Dir(path)) == root && !strings.EqualFold(entry.Name(), "Plugins") {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(entry.Name())
			if !entry.Type().IsRegular() || !strings.EqualFold(ext, ".uplugin") {
				return nil
			}
			name := strings.TrimSuffix(entry.Name(), ext)
			end := strings.LastIndexByte(name, '_')
			if end < 1 || !strings.EqualFold(name[:end], parent) {
				return nil
			}
			suffix := name[end+1:]
			if !strings.EqualFold(suffix, "30Hz") && CanonicalPlatform(suffix) == "" {
				return nil
			}
			child, err := readPlatformDescriptor(path)
			if err != nil {
				return err
			}
			if child.IsExtension {
				r.extensions = append(r.extensions, platformExtension{file: path, targets: child.extensionTargets(suffix)})
				r.descriptor.merge(child)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// UBT merges modules by name AND host type. Preserve the difference between
// an absent module allow list (unrestricted) and a present empty one (none).
func (d *platformDescriptor) merge(child *platformDescriptor) {
	d.SupportedTargetPlatforms = append(d.SupportedTargetPlatforms, child.SupportedTargetPlatforms...)
	for _, m := range child.Modules {
		idx := slices.IndexFunc(d.Modules, func(base moduleRule) bool {
			return m.Name == base.Name && strings.EqualFold(m.Type, base.Type)
		})
		if idx < 0 {
			d.Modules = append(d.Modules, m)
			continue
		}
		base := &d.Modules[idx]
		if base.PlatformAllowList == nil {
			base.PlatformAllowList = m.PlatformAllowList
		} else {
			base.PlatformAllowList = append(base.PlatformAllowList, m.PlatformAllowList...)
		}
		base.PlatformDenyList = append(base.PlatformDenyList, m.PlatformDenyList...)
	}
}

func hasRule(list []string, name string) bool {
	return slices.ContainsFunc(list, func(v string) bool { return strings.EqualFold(v, name) })
}

// Candidates includes blocked targets so the GUI can explain each exclusion.
func (r PlatformRules) Candidates() []string {
	list := slices.Clone(publicPlatforms)
	add := func(names []string) {
		for _, p := range names {
			if !hasRule(list, p) {
				list = append(list, p)
			}
		}
	}
	d := &r.descriptor
	add(d.SupportedTargetPlatforms)
	add(d.PlatformAllowList)
	add(d.PlatformDenyList)
	for _, m := range d.Modules {
		add(m.PlatformAllowList)
		add(m.PlatformDenyList)
	}
	return list
}

func (f platformFilter) rejection(p string) string {
	if hasRule(f.PlatformDenyList, p) {
		return "PlatformDenyList excludes " + p
	}
	if f.PlatformAllowList != nil && !hasRule(f.PlatformAllowList, p) {
		return "PlatformAllowList does not include " + p
	}
	return ""
}

func (m moduleRule) rejection(p string) string {
	if m.HasExplicitPlatforms && m.PlatformAllowList == nil {
		return "HasExplicitPlatforms requires an explicit PlatformAllowList"
	}
	return m.platformFilter.rejection(p)
}

// BuildPlugin requests UnrealGame Development and Shipping plus an optional
// UnrealEditor Development host. Target and configuration lists are separate
// from platform lists and must not turn editor helpers into game modules.
func (m moduleRule) builds(editor bool) bool {
	return m.buildsIn(editor, "Development") || !editor && m.buildsIn(false, "Shipping")
}

func (m moduleRule) buildsIn(editor bool, configuration string) bool {
	target := "Game"
	if editor {
		target = "Editor"
	}
	if len(m.TargetAllowList) > 0 && !hasRule(m.TargetAllowList, target) || hasRule(m.TargetDenyList, target) {
		return false
	}
	if len(m.TargetConfigurationAllowList) > 0 && !hasRule(m.TargetConfigurationAllowList, configuration) || hasRule(m.TargetConfigurationDenyList, configuration) {
		return false
	}
	switch strings.ToLower(m.Type) {
	case "editor", "editornocommandlet", "editorandprogram", "uncookedonly", "developer":
		return editor
	case "cookedonly":
		return !editor
	case "developertool":
		return strings.EqualFold(configuration, "Development")
	case "program":
		return false
	default:
		return true
	}
}

func (r PlatformRules) editorOnly() bool {
	return !slices.ContainsFunc(r.descriptor.Modules, func(m moduleRule) bool { return m.builds(false) })
}

func desktopPlatform(p string) bool {
	return p == "Windows" || p == "Mac" || p == "Linux"
}

// Allows uses the union of eligible game modules, constrained by the plugin
// descriptor. An unrelated editor module never re-enables a denied game target.
func (r PlatformRules) Allows(platform string) (bool, string) {
	p := CanonicalPlatform(platform)
	if p == "" {
		return false, "Invalid platform identifier"
	}
	d := &r.descriptor
	if (d.HasExplicitPlatforms || len(d.SupportedTargetPlatforms) > 0) && !hasRule(d.SupportedTargetPlatforms, p) {
		return false, "SupportedTargetPlatforms does not include " + p
	}
	if reason := d.rejection(p); reason != "" {
		return false, reason
	}
	if len(d.Modules) == 0 {
		return true, ""
	}
	editor := r.editorOnly()
	if editor && !desktopPlatform(p) {
		return false, "No game module for " + p
	}
	reason := "No module supports the requested build target"
	for _, m := range d.Modules {
		if !m.builds(editor) {
			continue
		}
		why := m.rejection(p)
		if why == "" {
			return true, ""
		}
		reason = m.Name + " · " + why
	}
	return false, reason
}

// ExcludedModules reports partial support, such as a runtime module excluded
// on mobile while another runtime module can still be built there.
func (r PlatformRules) ExcludedModules(platform string) []string {
	p, editor := CanonicalPlatform(platform), r.editorOnly()
	var excluded []string
	for _, m := range r.descriptor.Modules {
		if m.builds(editor) && m.rejection(p) != "" {
			excluded = append(excluded, m.Name)
		}
	}
	return excluded
}

func (r PlatformRules) RequiresBinaries(platform string) bool {
	return r.RequiresGameBinaries(platform) || r.RequiresEditorBinaries(platform)
}

func (r PlatformRules) RequiresGameBinaries(platform string) bool {
	allowed, _ := r.Allows(platform)
	return allowed && !r.editorOnly()
}

// RequiresGameConfiguration lets output checks distinguish a configuration
// deliberately excluded by every module from one silently omitted by UAT.
func (r PlatformRules) RequiresGameConfiguration(platform, configuration string) bool {
	p := CanonicalPlatform(platform)
	if !strings.EqualFold(configuration, "Development") && !strings.EqualFold(configuration, "Shipping") {
		return false
	}
	if ok, _ := r.Allows(p); !ok {
		return false
	}
	return slices.ContainsFunc(r.descriptor.Modules, func(m moduleRule) bool {
		return m.buildsIn(false, configuration) && m.rejection(p) == ""
	})
}

func (r PlatformRules) RequiresEditorBinaries(platform string) bool {
	p := CanonicalPlatform(platform)
	if ok, _ := r.Allows(p); !ok || !desktopPlatform(p) {
		return false
	}
	return slices.ContainsFunc(r.descriptor.Modules, func(m moduleRule) bool { return m.builds(true) && m.rejection(p) == "" })
}

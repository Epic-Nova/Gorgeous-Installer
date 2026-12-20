package publishing

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PlatformCheck is a local preflight result. Ready for an SSH job means its
// local configuration is valid. The remote host is only contacted at build time.
type PlatformCheck struct {
	Version string
	Ready   bool
	Detail  string
	Remote  string
}
type PlatformOption struct {
	Name    string
	Allowed bool
	Reason  string
	Checks  []PlatformCheck
}

func platformValue(values map[string]string, platform, version string) string {
	if s, ok := values[platform+"@"+version]; ok {
		return s
	}
	return values[platform]
}

func normalizeOverrides(m map[string]string, base string) (map[string]string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for key, value := range m {
		p, v, hasVersion := strings.Cut(strings.TrimSpace(key), "@")
		k := CanonicalPlatform(p)
		if k == "" {
			return nil, fmt.Errorf("invalid platform override %q", key)
		}
		if hasVersion {
			if _, err := minor(v); err != nil {
				return nil, err
			}
			k += "@" + v
		}
		if _, ok := out[k]; ok {
			return nil, fmt.Errorf("duplicate override %s", k)
		}
		value = strings.TrimSpace(value)
		if strings.ContainsAny(value, "\x00\r\n") {
			return nil, fmt.Errorf("invalid value for %s", k)
		}
		if base != "" {
			value = abs(base, value)
		}
		out[k] = value
	}
	return out, nil
}
func resolvePlatformPaths(base string, c Config) (Config, error) {
	c.Plugin = abs(base, c.Plugin)
	c.EngineRoot = abs(base, c.EngineRoot)
	c.SDKScript = abs(base, c.SDKScript)
	c.Scratch = abs(base, c.Scratch)
	var err error
	if c.SDKPaths, err = normalizeOverrides(c.SDKPaths, base); err != nil {
		return c, err
	}
	if c.RemoteTargets, err = normalizeOverrides(c.RemoteTargets, ""); err != nil {
		return c, err
	}
	if c.RemoteEngineRoots, err = normalizeOverrides(c.RemoteEngineRoots, ""); err != nil {
		return c, err
	}
	return c, nil
}

// An Unreal project's iOS settings are suggestions. Only an explicit SSH
// destination from the reviewed publishing profile authorizes sending source.
func projectMacHint(plugin string) string {
	for d := filepath.Dir(plugin); d != "." && d != filepath.Dir(d); d = filepath.Dir(d) {
		if !strings.EqualFold(filepath.Base(d), "Plugins") {
			continue
		}
		f, err := os.Open(filepath.Join(filepath.Dir(d), "Config", "DefaultEngine.ini"))
		if err != nil {
			return ""
		}
		defer f.Close()
		section := false
		host, user := "", ""
		s := bufio.NewScanner(f)
		for s.Scan() {
			line := strings.TrimSpace(s.Text())
			if strings.HasPrefix(line, "[") {
				section = strings.EqualFold(line, "[/Script/IOSRuntimeSettings.IOSRuntimeSettings]")
				continue
			}
			if !section {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), "\"")
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "remoteservername":
				host = v
			case "rsyncusername":
				user = v
			}
		}
		if host == "" {
			return ""
		}
		if user != "" {
			host = user + "@" + host
		}
		if _, _, err := sshAddress(host); err != nil {
			return ""
		}
		return host
	}
	return ""
}

func localCheck(c Config, v, p string) (PlatformCheck, []string) {
	if c.EngineRoot == "" || !exists(uat(engineDir(c, v))) {
		return PlatformCheck{Version: v, Detail: "Missing RunUAT · " + uat(engineDir(c, v))}, nil
	}
	r, env := inspectSDK(c, v, p)
	r.Version = v
	return r, env
}

func checkPluginTarget(c Config, v, p, hint string) (PlatformCheck, []string) {
	host := platformValue(c.RemoteTargets, p, v)
	if host != "" {
		return remoteCheck(c, v, p, host), nil
	}
	if platformValue(c.RemoteEngineRoots, p, v) != "" {
		return PlatformCheck{Version: v, Detail: "Specify an SSH host for this remote engine root"}, nil
	}
	r, env := localCheck(c, v, p)
	if !r.Ready && hint != "" && isAppleTarget(p) {
		r.Detail += " · Unreal project suggests " + hint + " (set Remote target to use it)"
	}
	return r, env
}

func targetRules(r PlatformRules, p string) (bool, string) {
	ok, reason := r.Allows(p)
	if !ok {
		return false, reason
	}
	if files := r.RequiredExtensions(p); len(files) > 0 {
		for i, path := range files {
			files[i] = filepath.Base(path)
		}
		return false, "Platform extensions require a custom build job: " + strings.Join(files, ", ")
	}
	if excluded := r.ExcludedModules(p); len(excluded) > 0 {
		reason = "Excluded modules: " + strings.Join(excluded, ", ")
	}
	return true, reason
}

// DiscoverPlatforms performs only local reads. Disabled targets remain visible
// so a disallowed selection from an existing profile can be explained and fixed.
func DiscoverPlatforms(profilePath string, c Config) ([]PlatformOption, error) {
	file, err := filepath.Abs(profilePath)
	if err != nil {
		return nil, err
	}
	c, err = resolvePlatformPaths(filepath.Dir(file), c)
	if err != nil {
		return nil, err
	}
	var rules PlatformRules
	hint := ""
	if !c.SkipPlugin && c.Plugin != "" {
		rules, err = ReadPlatformRules(c.Plugin)
		if err != nil {
			return nil, err
		}
		hint = projectMacHint(c.Plugin)
	}
	lo, e := minor(c.First)
	if e != nil {
		return nil, e
	}
	hi, e := minor(c.Last)
	if e != nil {
		return nil, e
	}
	if hi < lo {
		return nil, fmt.Errorf("first engine version must not exceed the last")
	}
	var options []PlatformOption
	seen := map[string]bool{}
	add := func(choices []string) {
		for _, s := range choices {
			name := CanonicalPlatform(s)
			if name == "" || seen[strings.ToLower(name)] {
				continue
			}
			seen[strings.ToLower(name)] = true
			ok, reason := targetRules(rules, name)
			options = append(options, PlatformOption{Name: name, Allowed: ok, Reason: reason})
		}
	}
	add(rules.Candidates())
	add(c.Platforms)
	for _, it := range c.Items {
		add(it.Platforms)
	}
	for _, m := range []map[string]string{c.RemoteTargets, c.SDKPaths, c.RemoteEngineRoots} {
		keys := make([]string, 0, len(m))
		for k := range m {
			p, _, _ := strings.Cut(k, "@")
			keys = append(keys, p)
		}
		sort.Strings(keys)
		add(keys)
	}
	if c.SkipPlugin {
		return options, nil
	}
	for n := lo; n <= hi; n++ {
		v := fmt.Sprintf("5.%d", n)
		if c.EngineRoot != "" {
			add(enginePlatforms(c, v))
		}
	}
	for i := range options {
		option := &options[i]
		if !option.Allowed {
			continue
		}
		for n := lo; n <= hi; n++ {
			ch, _ := checkPluginTarget(c, fmt.Sprintf("5.%d", n), option.Name, hint)
			option.Checks = append(option.Checks, ch)
		}
	}
	return options, nil
}

func checkPlan(c Config, jobs []task) ([]string, error) {
	lines := []string{"Output · " + c.Output}
	var rules PlatformRules
	var err error
	var problems []string
	hint := ""
	if !c.SkipPlugin {
		lines = append(lines, "Plugin · "+c.Plugin)
		rules, err = ReadPlatformRules(c.Plugin)
		if err != nil {
			return lines, err
		}
		hint = projectMacHint(c.Plugin)
	}
	if c.SDKScript != "" && (contains(c.Platforms, "Linux") || contains(c.Platforms, "LinuxArm64")) {
		lines = append(lines, "Linux SDK script · "+c.SDKScript)
	}
	report := func(v, p string, check PlatformCheck) {
		msg := fmt.Sprintf("UE %s · %s · %s", v, p, check.Detail)
		if !check.Ready {
			problems = append(problems, msg)
		}
		lines = append(lines, "  "+msg)
	}
	for _, j := range jobs {
		lines = append(lines, j.String())
		if j.item != nil {
			if !exists(j.item.Path) {
				problems = append(problems, "Missing file: "+j.item.Path)
				continue
			}
			if strings.EqualFold(filepath.Ext(j.item.Path), ".uproject") {
				check, _ := localCheck(c, j.version, j.platform)
				report(j.version, j.platform, check)
			}
			continue
		}
		for _, p := range c.Platforms {
			ok, reason := targetRules(rules, p)
			if !ok {
				report(j.version, p, PlatformCheck{Detail: reason})
				continue
			}
			check, _ := checkPluginTarget(c, j.version, p, hint)
			if reason != "" {
				check.Detail += " · " + reason
			}
			report(j.version, p, check)
		}
	}
	if len(problems) > 0 {
		return lines, fmt.Errorf("preflight failed\n%s", strings.Join(problems, "\n"))
	}
	return lines, nil
}

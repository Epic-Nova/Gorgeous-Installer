// Package publishing prepares release artifacts using local or configured SSH
// build hosts. Release registration and delivery to S3 are separate operations.
package publishing

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Config struct {
	Slug              string            `json:"slug,omitempty"`
	Name              string            `json:"name"`
	Plugin            string            `json:"plugin"`
	EngineRoot        string            `json:"engineRoot"`
	Output            string            `json:"output"`
	First             string            `json:"first"`
	Last              string            `json:"last"`
	SDKScript         string            `json:"sdkScript,omitempty"`
	Scratch           string            `json:"scratch,omitempty"`
	Platforms         []string          `json:"platforms"`
	SDKPaths          map[string]string `json:"sdkPaths,omitempty"`
	RemoteTargets     map[string]string `json:"remoteTargets,omitempty"`
	RemoteEngineRoots map[string]string `json:"remoteEngineRoots,omitempty"`
	SkipPlugin        bool              `json:"skipPlugin,omitempty"`
	Items             []Item            `json:"items"`
}

type Item struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Path      string   `json:"path"`
	Engine    string   `json:"engine,omitempty"`
	Platforms []string `json:"platforms,omitempty"`
	Args      []string `json:"args,omitempty"`
	Disabled  bool     `json:"disabled,omitempty"`
}

func Default() Config {
	return Config{Name: "MyPlugin", EngineRoot: "D:/UnrealEngine", Output: "Exports", First: "5.0", Last: "5.9", Platforms: []string{"Windows", "Linux"}, Items: []Item{}}
}
func Discover() string {
	exe, _ := os.Executable()
	for _, p := range []string{os.Getenv("GORGEOUS_PUBLISH_PROFILE"), "GorgeousPublish.json", filepath.Join(filepath.Dir(exe), "GorgeousPublish.json")} {
		if p != "" && exists(p) {
			a, _ := filepath.Abs(p)
			return a
		}
	}
	return ""
}
func Load(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil {
		return c, err
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return c, fmt.Errorf("unexpected trailing data in %s", path)
	}
	return c, nil
}
func Save(path string, c Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if strings.ToLower(filepath.Ext(path)) != ".json" {
		return fmt.Errorf("select a .json profile")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".profile-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	ce := tmp.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tmp.Name(), path)
}
func exists(p string) bool { f, e := os.Stat(p); return e == nil && f.Mode().IsRegular() }
func abs(base, s string) string {
	if s == "" || filepath.IsAbs(s) {
		return s
	}
	return filepath.Join(base, s)
}
func minor(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "5."))
	if err != nil || n < 0 || n > 99 || fmt.Sprintf("5.%d", n) != s {
		return 0, fmt.Errorf("expected UE 5.x starting at 5.0, got %q", s)
	}
	return n, nil
}
func normalizePlatforms(p []string) ([]string, error) {
	out := make([]string, 0, len(p))
	seen := map[string]bool{}
	for _, v := range p {
		name := CanonicalPlatform(strings.TrimSpace(v))
		if name == "" || seen[strings.ToLower(name)] {
			return nil, fmt.Errorf("invalid or duplicate platform %q", v)
		}
		seen[strings.ToLower(name)] = true
		out = append(out, name)
	}
	return out, nil
}
func contains(p []string, v string) bool {
	for _, x := range p {
		if x == v {
			return true
		}
	}
	return false
}

var safeName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9 _.-]*$")

func validName(s string) bool { return safeName.MatchString(s) && strings.TrimRight(s, ". ") == s }

type task struct {
	version, platform string
	item              *Item
}

func (t task) String() string {
	if t.item == nil {
		return "Plugin · UE " + t.version + " · " + t.platform + " · encrypted ZIP"
	}
	return fmt.Sprintf("%s · %s · UE %s · %s · %s %q", t.item.Kind, t.item.Name, t.version, t.platform, t.item.Path, t.item.Args)
}
func resolve(path string, c Config) (Config, string, []task, error) {
	file, err := filepath.Abs(path)
	base := filepath.Dir(file)
	bad := func(err error) (Config, string, []task, error) { return c, base, nil, err }
	if err != nil {
		return bad(err)
	}
	if path == "" {
		return bad(fmt.Errorf("choose a JSON profile path"))
	}
	if !validName(c.Name) || c.Output == "" || len(c.Platforms) == 0 || (c.Slug != "" && !validName(c.Slug)) {
		return bad(fmt.Errorf("a valid release name, output directory and platform are required"))
	}
	if c.Platforms, err = normalizePlatforms(c.Platforms); err != nil {
		return bad(err)
	}
	lo, err := minor(c.First)
	if err != nil {
		return bad(err)
	}
	hi, err := minor(c.Last)
	if err != nil {
		return bad(err)
	}
	if lo > hi {
		return bad(fmt.Errorf("first engine version must not exceed the last"))
	}
	c, err = resolvePlatformPaths(base, c)
	if err != nil {
		return bad(err)
	}
	c.Output = abs(base, c.Output)
	var jobs []task
	if !c.SkipPlugin {
		if !strings.EqualFold(filepath.Ext(c.Plugin), ".uplugin") {
			return bad(fmt.Errorf("select a .uplugin and the parent folder of UE_5.x"))
		}
		for n := lo; n <= hi; n++ {
			jobs = append(jobs, task{fmt.Sprintf("5.%d", n), strings.Join(c.Platforms, " + "), nil})
		}
	}
	names := map[string]bool{}
	for _, it := range c.Items {
		if it.Disabled {
			continue
		}
		if it.Platforms, err = normalizePlatforms(it.Platforms); err != nil {
			return bad(err)
		}
		if !validName(it.Name) || (it.Kind != "demo" && it.Kind != "example") {
			return bad(fmt.Errorf("use a unique demo or example name for %q", it.Name))
		}
		it.Path = abs(base, it.Path)
		switch strings.ToLower(filepath.Ext(it.Path)) {
		case ".uproject", ".ps1", ".sh":
		default:
			return bad(fmt.Errorf("%s requires a .uproject, .ps1 or .sh path", it.Name))
		}
		if it.Engine == "" {
			it.Engine = c.First
		}
		if _, err = minor(it.Engine); err != nil {
			return bad(err)
		}
		for _, p := range c.Platforms {
			if len(it.Platforms) > 0 && !contains(it.Platforms, p) {
				continue
			}
			if strings.EqualFold(filepath.Ext(it.Path), ".uproject") && p != "Windows" && p != "Linux" {
				return bad(fmt.Errorf("%s: direct project jobs support Windows and Linux; use a platform-specific script for %s", it.Name, p))
			}
			k := strings.ToLower(it.Name + "/" + p)
			if names[k] {
				return bad(fmt.Errorf("duplicate target %s", k))
			}
			names[k] = true
			jobs = append(jobs, task{it.Engine, p, &it})
		}
	}
	if len(jobs) == 0 {
		return bad(fmt.Errorf("no selected builds"))
	}
	return c, base, jobs, nil
}

func Plan(path string, c Config) ([]string, error) {
	c, _, jobs, err := resolve(path, c)
	if err != nil {
		return nil, err
	}
	return checkPlan(c, jobs)
}

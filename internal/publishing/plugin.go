package publishing

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
)

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	data, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read plugin Git revision (%s): %w", dir, err)
	}
	return strings.TrimRight(string(data), "\n\r"), nil
}
func revision(ctx context.Context, plugin string) (string, error) {
	dir, name := filepath.Dir(plugin), filepath.Base(plugin)
	// A stamped working descriptor can differ only in its VersionName.
	status, err := git(ctx, dir, "-c", "status.relativePaths=true", "status", "--short", "--untracked-files=normal", "--", ".")
	if err != nil {
		// Exporting an unversioned local plugin is supported. Never invent a revision.
		if _, e := git(ctx, dir, "rev-parse", "--is-inside-work-tree"); e != nil {
			for d := dir; ; d = filepath.Dir(d) {
				if _, e = os.Stat(filepath.Join(d, ".git")); e == nil {
					return "", err
				}
				if filepath.Dir(d) == d {
					break
				}
			}
			return "", nil
		}
		return "", err
	}
	for _, line := range strings.Split(status, "\n") {
		if line == "" {
			continue
		}
		if len(line) < 4 || strings.TrimSpace(line[3:]) != name {
			return "", fmt.Errorf("commit plugin changes before building: %s", line)
		}
		current, e := os.ReadFile(plugin)
		if e != nil {
			return "", e
		}
		prev, e := git(ctx, dir, "show", "HEAD:./"+name)
		if e != nil {
			return "", e
		}
		var a, z map[string]any
		if json.Unmarshal(normalizeDescriptorJSON(current), &a) != nil || json.Unmarshal(normalizeDescriptorJSON([]byte(prev)), &z) != nil {
			return "", fmt.Errorf("invalid plugin descriptor")
		}
		delete(a, "VersionName")
		delete(z, "VersionName")
		if !reflect.DeepEqual(a, z) {
			return "", fmt.Errorf("commit plugin descriptor changes before building")
		}
	}
	return git(ctx, dir, "rev-parse", "--short=7", "HEAD")
}

var oldHash = regexp.MustCompile("(?i)-[a-f0-9]{7,40}$")

func stamp(path, hash string) error {
	if hash == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var obj map[string]any
	if err = json.Unmarshal(normalizeDescriptorJSON(data), &obj); err != nil {
		return err
	}
	name, _ := obj["VersionName"].(string)
	if name == "" {
		name = "1.0"
	}
	obj["VersionName"] = oldHash.ReplaceAllString(name, "") + "-" + hash
	data, err = json.MarshalIndent(obj, "", "\t")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}
func snapshot(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == src {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || contains([]string{"Intermediate", "Saved", "DerivedDataCache"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected link in plugin: %s", path)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		u := filepath.ToSlash(rel)
		if strings.HasPrefix(u, ".") || strings.HasPrefix(u, "Binaries/") && !strings.HasPrefix(u, "Binaries/ThirdParty/") {
			return nil
		}
		// Keep vendor binaries in binary-only plugins, but rebuild modules that
		// ship source to avoid mixing outputs from different engine versions.
		if owner, binary, ok := strings.Cut(u, "/Binaries/"); ok && !strings.HasPrefix(binary, "ThirdParty/") {
			if info, e := os.Stat(filepath.Join(src, owner, "Source")); e == nil && info.IsDir() {
				return nil
			}
		}
		return copyFile(path, filepath.Join(dst, rel))
	})
}
func (b *builder) plugin(ctx context.Context, version, dir, password string) error {
	name := filepath.Base(b.Plugin)
	root := strings.TrimSuffix(name, filepath.Ext(name))
	src := filepath.Join(dir, "Source", root)
	out := filepath.Join(dir, "Package")
	if rel, _ := filepath.Rel(filepath.Dir(b.Plugin), dir); filepath.IsLocal(rel) {
		return fmt.Errorf("choose a scratch directory outside the plugin")
	}
	if err := snapshot(filepath.Dir(b.Plugin), src); err != nil {
		return err
	}
	rev, err := revision(ctx, b.Plugin)
	if err != nil {
		return err
	}
	if rev != b.release.Commit {
		return fmt.Errorf("plugin changed from %s to %s. Restart the full export to keep every engine on the same revision", b.release.Commit, rev)
	}
	descriptor := filepath.Join(src, name)
	if err = stamp(descriptor, rev); err != nil {
		return err
	}
	rules, err := ReadPlatformRules(descriptor)
	if err != nil {
		return err
	}
	// Recheck the staged input before starting any local or remote task.
	var local, remote, names []string
	for _, p := range b.Platforms {
		if ok, reason := targetRules(rules, p); !ok {
			return fmt.Errorf("%s: %s", p, reason)
		}
		names = append(names, UnrealPlatform(p))
		if platformValue(b.RemoteTargets, p, version) != "" {
			remote = append(remote, p)
		} else {
			local = append(local, p)
		}
	}
	// Capture remote input before UAT can create intermediate files in the local copy.
	archive := filepath.Join(dir, "PluginSource.zip")
	if len(remote) > 0 {
		if err = makeArchive(ctx, src, root, archive, ""); err != nil {
			return err
		}
	}
	if len(local) > 0 {
		if err = b.localPlugin(ctx, version, src, name, out, dir, local, rules); err != nil {
			return err
		}
	}
	for i, p := range remote {
		result, e := b.remotePlugin(ctx, version, p, root, archive, dir)
		if e != nil {
			return e
		}
		if e = verifyTarget(result, name, p, rules, true); e != nil {
			return e
		}
		if i == 0 && len(local) == 0 {
			if e = os.Rename(result, out); e != nil {
				return e
			}
		} else if e = mergeTarget(result, out, p); e != nil {
			return e
		}
	}
	if err = stamp(filepath.Join(out, name), rev); err != nil {
		return err
	}
	tag := strings.Join(names, "+")
	file := filepath.Join(b.Output, root+"_UE_"+version+"_"+tag+".zip")
	if err = makeArchive(ctx, out, root, file, password); err != nil {
		return err
	}
	return b.release.record(b.Output, file, "plugin")
}

// The Windows launcher supplies Linux game targets only. Keep the original
// .precompiled manifests and .o files that UBT uses. Bundle the same modules
// as native static libraries for the Linux binary directory.
func (b *builder) linuxModules(ctx context.Context, src, name, out, dir, sdk, version string, rules PlatformRules) error {
	editor := rules.RequiresEditorBinaries("Linux")
	bin := filepath.Join(out, "Binaries", "Linux")
	intermediate := filepath.Join(out, "Intermediate", "Build", "Linux")
	groups := map[string][]string{}
	err := filepath.WalkDir(intermediate, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !strings.HasSuffix(path, ".o") {
			return nil
		}
		cfg := ""
		for _, s := range []string{"Development", "Shipping"} {
			if strings.Contains(filepath.ToSlash(path), "/"+s+"/") {
				cfg = s
			}
		}
		if cfg != "" {
			key := cfg + "/" + filepath.Base(filepath.Dir(path))
			groups[key] = append(groups[key], path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("missing UnrealGame Linux build products: %w", err)
	}
	tool := "llvm-ar"
	if runtime.GOOS == "windows" {
		tool = filepath.Join(sdk, "x86_64-unknown-linux-gnu", "bin", "llvm-ar.exe")
	}
	configs := map[string]bool{}
	for key, objects := range groups {
		dst := filepath.Join(bin, filepath.Dir(key), "lib"+filepath.Base(key)+".a")
		if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		if err = b.execute(ctx, out, nil, tool, append([]string{"rcs", dst}, objects...)...); err != nil {
			return err
		}
		configs[filepath.Dir(key)] = true
	}
	for _, cfg := range []string{"Development", "Shipping"} {
		if rules.RequiresGameConfiguration("Linux", cfg) && !configs[cfg] {
			return fmt.Errorf("UE %s omitted Linux %s objects", version, cfg)
		}
	}
	native := os.Getenv("GORGEOUS_LINUX_ENGINE_ROOT")
	if editor && runtime.GOOS == "windows" && native != "" {
		toWSL := func(path string) (string, error) {
			data, e := exec.CommandContext(ctx, "wsl.exe", "--exec", "wslpath", "-u", path).Output()
			return strings.TrimSpace(string(data)), e
		}
		plugin, e := toWSL(filepath.Join(src, name))
		if e != nil {
			return e
		}
		pkg := filepath.Join(dir, "Native")
		pkgPath, e := toWSL(pkg)
		if e != nil {
			return e
		}
		script := strings.TrimRight(native, "/") + "/UE_" + version + "/Engine/Build/BatchFiles/RunUAT.sh"
		if e = b.execute(ctx, dir, nil, "wsl.exe", "--exec", "bash", script, "BuildPlugin", "-Plugin="+plugin, "-Package="+pkgPath, "-NoTargetPlatforms", "-unattended", "-NoP4"); e != nil {
			return e
		}
		if e = os.CopyFS(bin, os.DirFS(filepath.Join(pkg, "Binaries", "Linux"))); e != nil {
			return e
		}
	}
	if editor && (runtime.GOOS != "windows" || native != "") {
		modules, _ := filepath.Glob(filepath.Join(bin, "*.so"))
		if !exists(filepath.Join(bin, "UnrealEditor.modules")) || len(modules) == 0 {
			return fmt.Errorf("missing Linux editor .so modules")
		}
	} else {
		b.log("Linux game binaries only. For native editor modules set GORGEOUS_LINUX_ENGINE_ROOT to the WSL engine parent.")
	}
	return nil
}

package publishing

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// UAT adds an environment to the child process only. Two SDKs using the same
// variable must agree for a combined BuildPlugin invocation.
func (b *builder) localEnvironment(ctx context.Context, version string, platforms []string) ([]string, error) {
	var env []string
	values := map[string]string{}
	for _, p := range platforms {
		check, extra := localCheck(b.Config, version, p)
		if !check.Ready {
			return nil, fmt.Errorf("%s: %s", p, check.Detail)
		}
		if runtime.GOOS == "windows" && (p == "Linux" || p == "LinuxArm64") && len(extra) == 0 {
			sdk, err := b.linuxSDK(ctx, version)
			if err != nil {
				return nil, err
			}
			resolved := b.Config
			resolved.SDKPaths = map[string]string{p: sdk}
			resolved.SDKScript = ""
			check, extra = localCheck(resolved, version, p)
			if !check.Ready || len(extra) == 0 {
				return nil, fmt.Errorf("%s resolver returned an incompatible SDK: %s", p, check.Detail)
			}
		}
		for _, kv := range extra {
			k, v, _ := strings.Cut(kv, "=")
			if prev, ok := values[k]; ok {
				if prev != v {
					return nil, fmt.Errorf("conflicting %s paths for UE %s. Use separate builds or one compatible SDK", k, version)
				}
				continue
			}
			env = append(env, kv)
			values[k] = v
		}
	}
	return env, nil
}

func localPluginArgs(descriptor, out string, platforms []string, host string) []string {
	var names []string
	for _, p := range platforms {
		names = append(names, UnrealPlatform(p))
	}
	args := []string{"BuildPlugin", "-Plugin=" + descriptor, "-Package=" + out, "-TargetPlatforms=" + strings.Join(names, "+"), "-Rocket", "-Unattended", "-NoP4", "-UTF8Output"}
	if !contains(names, host) {
		args = append(args, "-NoHostPlatform")
	}
	return args
}

func (b *builder) localPlugin(ctx context.Context, version, src, name, out, dir string, platforms []string, rules PlatformRules) error {
	env, err := b.localEnvironment(ctx, version, platforms)
	if err != nil {
		return err
	}
	args := localPluginArgs(filepath.Join(src, name), out, platforms, sdkHost())
	if err = b.automation(ctx, version, env, args...); err != nil {
		return err
	}
	for _, p := range platforms {
		native := UnrealPlatform(p) == sdkHost()
		if p == "Linux" && rules.RequiresGameBinaries(p) {
			sdk := ""
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "LINUX_MULTIARCH_ROOT="); ok {
					sdk = v
				}
			}
			if err = b.linuxModules(ctx, src, name, out, dir, sdk, version, rules); err != nil {
				return err
			}
		}
		if err = verifyTarget(out, name, p, rules, native); err != nil {
			return err
		}
	}
	return nil
}

// BuildPlugin can silently filter unavailable target platforms. A descriptor
// alone is sufficient only for a plugin with no modules.
func verifyTarget(out, name, p string, rules PlatformRules, native bool) error {
	target := UnrealPlatform(p)
	if !exists(filepath.Join(out, name)) {
		return fmt.Errorf("BuildPlugin omitted %s", name)
	}
	if !rules.RequiresBinaries(p) {
		return nil
	}
	if rules.RequiresEditorBinaries(p) && (native || !rules.RequiresGameBinaries(p)) {
		if !exists(filepath.Join(out, "Binaries", target, "UnrealEditor.modules")) {
			return fmt.Errorf("missing %s editor modules. Use a native build host", target)
		}
	}
	if !rules.RequiresGameBinaries(p) {
		return nil
	}
	// Monolithic targets can have no Binaries directory. UBT publishes their
	// objects and .precompiled manifests under Intermediate/Build/<platform>.
	for _, dir := range []string{filepath.Join(out, "Intermediate", "Build", target), filepath.Join(out, "Binaries", target)} {
		found := false
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".o", ".obj", ".a", ".lib", ".precompiled", ".dll", ".so", ".dylib":
				if !strings.HasPrefix(strings.ToLower(d.Name()), "unrealeditor") && !strings.Contains(filepath.ToSlash(path), "/UnrealEditor/") {
					found = true
					return filepath.SkipAll
				}
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if found {
			return nil
		}
	}
	return fmt.Errorf("UE produced no %s game binaries or precompiled build products. Check the installed target, module rules and SDK", target)
}

// Keep a single authoritative descriptor, source tree and set of content.
// Additional remote hosts contribute only their own platform build products.
func mergeTarget(src, dst, p string) error {
	platform := UnrealPlatform(p)
	for _, part := range []string{filepath.Join("Binaries", platform), filepath.Join("Intermediate", "Build", platform)} {
		from := filepath.Join(src, part)
		if _, err := os.Stat(from); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		to := filepath.Join(dst, part)
		if err := os.MkdirAll(to, 0755); err != nil {
			return err
		}
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			return fmt.Errorf("merge %s: %w", p, err)
		}
	}
	return nil
}

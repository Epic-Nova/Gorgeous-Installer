package publishing

import (
	"context"
	"fmt"
	"gorgeous-installer/internal/processcontrol"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func engineDir(c Config, v string) string { return filepath.Join(c.EngineRoot, "UE_"+v) }
func uat(engine string) string {
	ext := ".bat"
	if runtime.GOOS != "windows" {
		ext = ".sh"
	}
	return filepath.Join(engine, "Engine", "Build", "BatchFiles", "RunUAT"+ext)
}

type builder struct {
	Config
	root, scratch string
	log           func(string)
	sdk           map[string]string
	release       Release
}
type progressWriter struct{ log func(string) }

func (w *progressWriter) Write(b []byte) (int, error) {
	for _, s := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if s != "" {
			w.log(strings.TrimSpace(s))
		}
	}
	return len(b), nil
}
func (b *builder) execute(ctx context.Context, dir, sdk, program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	if sdk != "" {
		cmd.Env = append(os.Environ(), "LINUX_MULTIARCH_ROOT="+sdk+string(filepath.Separator))
	}
	w := &progressWriter{b.log}
	cmd.Stdout = w
	cmd.Stderr = w
	if err := processcontrol.Start(cmd); err != nil {
		return err
	}
	if err := processcontrol.Wait(cmd); err != nil {
		return fmt.Errorf("%s failed: %w", filepath.Base(program), err)
	}
	return ctx.Err()
}
func (b *builder) linuxSDK(ctx context.Context, v string) (string, error) {
	if runtime.GOOS != "windows" {
		return "", nil
	}
	if path, ok := b.sdk[v]; ok {
		return path, nil
	}
	path := os.Getenv("LINUX_MULTIARCH_ROOT")
	if b.SDKScript != "" {
		cmd := exec.CommandContext(ctx, "pwsh", "-NoProfile", "-NonInteractive", "-Command",
			"$ErrorActionPreference='Stop'; . $env:GT_RESOLVER; $s=Resolve-GorgeousLinuxSdk -EngineRoot $env:GT_ENGINE -CacheRoot $env:GT_CACHE; Write-Output $s")
		cmd.Env = append(os.Environ(), "GT_RESOLVER="+b.SDKScript, "GT_ENGINE="+engineDir(b.Config, v), "GT_CACHE="+filepath.Join(b.scratch, "LinuxSDK"))
		cmd.Stderr = &progressWriter{b.log}
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("Linux SDK for %s: %w", v, err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		path = strings.TrimSpace(lines[len(lines)-1])
	}
	if path == "" || !exists(filepath.Join(path, "x86_64-unknown-linux-gnu", "bin", "clang++.exe")) {
		return "", fmt.Errorf("set LINUX_MULTIARCH_ROOT or choose an SDK resolver for UE %s", v)
	}
	b.sdk[v] = filepath.Clean(path)
	return b.sdk[v], nil
}
func (b *builder) automation(ctx context.Context, v, sdk string, args ...string) error {
	runner := uat(engineDir(b.Config, v))
	if runtime.GOOS != "windows" {
		return b.execute(ctx, b.root, sdk, "bash", append([]string{runner}, args...)...)
	}
	// A batch launcher is run by cmd.exe. Do not let profile fields introduce shell operators.
	for _, arg := range append([]string{runner}, args...) {
		if strings.ContainsAny(arg, "\r\n&|<>^%!\"") {
			return fmt.Errorf("unsupported shell metacharacter in UAT path or argument %q", arg)
		}
	}
	return b.execute(ctx, b.root, sdk, runner, args...)
}
func copyFile(src, dst string) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = os.MkdirAll(filepath.Dir(dst), 0755); e != nil {
		return e
	}
	target, e := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if e != nil {
		return e
	}
	defer os.Remove(target.Name())
	_, e = io.Copy(target, f)
	closeErr := target.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(target.Name(), dst)
}
func (b *builder) item(ctx context.Context, j task, dir string) error {
	it := j.item
	dest := filepath.Join(b.Output, map[string]string{"demo": "Demos", "example": "Examples"}[it.Kind])
	if strings.EqualFold(filepath.Ext(it.Path), ".uproject") {
		target, ext, sdk := "Win64", ".zip", ""
		if j.platform == "Linux" {
			var err error
			target = "Linux"
			ext = ".tar.gz"
			sdk, err = b.linuxSDK(ctx, j.version)
			if err != nil {
				return err
			}
		}
		// Isolate generated intermediates and caches on the selected scratch drive.
		projectRoot := filepath.Dir(it.Path)
		if rel, _ := filepath.Rel(projectRoot, dir); filepath.IsLocal(rel) {
			return fmt.Errorf("choose a scratch directory outside %s", projectRoot)
		}
		work := filepath.Join(dir, "Project")
		if err := snapshot(projectRoot, work); err != nil {
			return err
		}
		file := filepath.Join(work, filepath.Base(it.Path))
		if err := b.automation(ctx, j.version, sdk, "BuildCookRun", "-project="+file, "-noP4", "-utf8output", "-unattended", "-platform="+target, "-clientconfig=Shipping", "-build", "-cook", "-stage", "-pak", "-iostore", "-compressed", "-archive", "-archivedirectory="+dir, "-nodebuginfo", "-nocompileuat", "-ubtargs=-WaitMutex"); err != nil {
			return err
		}
		src := filepath.Join(dir, j.platform)
		project := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
		launcher := project + ".exe"
		if target == "Linux" {
			launcher = project + ".sh"
		}
		if !exists(filepath.Join(src, launcher)) {
			return fmt.Errorf("UAT did not create %s", launcher)
		}
		if err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && (strings.HasPrefix(d.Name(), "Manifest_") && filepath.Dir(path) == src || contains([]string{".debug", ".sym", ".pdb"}, strings.ToLower(filepath.Ext(path)))) {
				return os.Remove(path)
			}
			return nil
		}); err != nil {
			return err
		}
		name := it.Name + "-" + j.platform
		out := filepath.Join(dest, name+ext)
		if e := makeArchive(ctx, src, name, out, ""); e != nil {
			return e
		}
		return b.release.record(b.Output, out, it.Kind)
	}
	prog := "pwsh"
	args := []string{"-NoProfile", "-NonInteractive", "-File", it.Path}
	if strings.EqualFold(filepath.Ext(it.Path), ".sh") {
		prog = "bash"
		args = []string{it.Path}
	}
	sub := strings.NewReplacer("{platform}", j.platform, "{output}", dir, "{engine}", engineDir(b.Config, j.version), "{version}", j.version, "{root}", b.root)
	for _, arg := range it.Args {
		args = append(args, sub.Replace(arg))
	}
	if err := b.execute(ctx, filepath.Dir(it.Path), "", prog, args...); err != nil {
		return err
	}
	count := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || !allowedProduct(path) {
			return nil
		}
		dst := filepath.Join(dest, d.Name())
		for _, prev := range b.release.Artifacts {
			if strings.EqualFold(filepath.Base(prev.Path), d.Name()) {
				return fmt.Errorf("duplicate output %s", d.Name())
			}
		}
		if err = copyFile(path, dst); err != nil {
			return err
		}
		count++
		return b.release.record(b.Output, dst, it.Kind)
	})
	if err == nil && count == 0 {
		return fmt.Errorf("%s produced no ZIP, EXE or tar.gz in {output}", it.Name)
	}
	return err
}

// Run executes only an explicitly requested local build. Build profiles are trusted code.
func Run(ctx context.Context, path string, c Config, password string, log func(string)) error {
	if _, err := Plan(path, c); err != nil {
		return err
	}
	c, base, jobs, err := resolve(path, c)
	if err != nil {
		return err
	}
	if log == nil {
		log = func(string) {}
	}
	if !c.SkipPlugin && strings.TrimSpace(password) == "" {
		return fmt.Errorf("a nonempty plugin archive password is required")
	}
	if c.Scratch == "" {
		c.Scratch = os.TempDir()
	}
	if err = os.MkdirAll(c.Scratch, 0700); err != nil {
		return err
	}
	if err = os.MkdirAll(c.Output, 0755); err != nil {
		return err
	}
	if c.Slug == "" {
		c.Slug = strings.ReplaceAll(c.Name, " ", "")
	}
	b := builder{Config: c, root: base, scratch: c.Scratch, log: log, sdk: map[string]string{}, release: Release{Name: c.Name, Slug: c.Slug}}
	if !c.SkipPlugin {
		b.release.Commit, err = revision(ctx, c.Plugin)
		if err != nil {
			return err
		}
		log("Plugin revision " + b.release.Commit)
	}
	for i, j := range jobs {
		if err = ctx.Err(); err != nil {
			return err
		}
		log(fmt.Sprintf("[%d/%d] %s", i+1, len(jobs), j.String()))
		dir, e := os.MkdirTemp(c.Scratch, "gt-")
		if e != nil {
			return e
		}
		if j.item != nil {
			err = b.item(ctx, j, dir)
		} else {
			err = b.plugin(ctx, j.version, dir, password)
		}
		if cleanup := os.RemoveAll(dir); cleanup != nil {
			log("Temporary directory retained: " + dir)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", j.String(), err)
		}
	}
	if err = b.release.save(c.Output); err != nil {
		return err
	}
	log(fmt.Sprintf("Verified %d release files · %s", len(b.release.Artifacts), filepath.Join(c.Output, "release.json")))
	return nil
}

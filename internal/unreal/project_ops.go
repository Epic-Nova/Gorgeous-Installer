package unreal

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gorgeous-installer/internal/processcontrol"
	"gorgeous-installer/internal/settings"
)

// OpenProject launches the Unreal Editor for the given project in the background.
func OpenProject(uprojectPath string) error {
	absPath, err := filepath.Abs(uprojectPath)
	if err != nil {
		return fmt.Errorf("invalid project path: %w", err)
	}

	_, enginePath, err := GetEngineVersionFromProject(absPath)
	if err != nil {
		return fmt.Errorf("failed to detect engine: %w", err)
	}

	editorBin := filepath.Join(enginePath, "Engine", "Binaries", "Linux", "UnrealEditor")
	if runtime.GOOS == "windows" {
		editorBin = filepath.Join(enginePath, "Engine", "Binaries", "Win64", "UnrealEditor.exe")
	}
	if runtime.GOOS == "darwin" {
		editorBin = filepath.Join(enginePath, "Engine", "Binaries", "Mac", "UnrealEditor.app", "Contents", "MacOS", "UnrealEditor")
	}
	if _, err := os.Stat(editorBin); err != nil {
		return fmt.Errorf("UnrealEditor not found at %s", editorBin)
	}

	cmd := exec.Command(editorBin, absPath, "-BypassGorgeousHook")
	hideWindow(cmd)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start UnrealEditor: %w", err)
	}

	// Detach process
	go func() {
		_ = cmd.Wait()
	}()

	return nil
}

// GenerateProjectFiles uses the default generation mode for this platform.
func GenerateProjectFiles(ctx context.Context, uprojectPath string, logFn func(string, ...any)) error {
	return GenerateProjectFilesWithMode(ctx, uprojectPath, settings.ProjectFilesFast, logFn)
}

// GenerateProjectFilesWithMode scopes Windows IDE generation without changing build targets.
func GenerateProjectFilesWithMode(ctx context.Context, uprojectPath, mode string, logFn func(string, ...any)) error {
	absPath, err := filepath.Abs(uprojectPath)
	if err != nil {
		return fmt.Errorf("invalid project path: %w", err)
	}

	_, enginePath, err := GetEngineVersionFromProject(absPath)
	if err != nil {
		return fmt.Errorf("failed to detect engine: %w", err)
	}

	if mode == "" {
		mode = settings.ProjectFilesFast
	}
	cmd, err := projectFileGeneratorCommand(ctx, enginePath, absPath, runtime.GOOS, mode)
	if err != nil {
		return err
	}

	if runtime.GOOS == "windows" {
		logFn("Starting GenerateProjectFiles (%s)...", mode)
	} else {
		logFn("Starting GenerateProjectFiles...")
	}

	hideWindow(cmd)
	cmd.Dir = filepath.Dir(absPath)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout

	started := time.Now()
	if err := processcontrol.Start(cmd); err != nil {
		return fmt.Errorf("GenerateProjectFiles failed to start: %w", err)
	}

	// Long UBT command lines can exceed Scanner's token limit. Keep draining
	// the pipe until EOF so a blocked writer cannot stall process shutdown.
	output := bufio.NewReader(stdout)
	var readErr error
	for readErr == nil {
		var line string
		line, readErr = output.ReadString('\n')
		if line = strings.TrimSpace(line); line != "" {
			logFn("%s", line)
		}
	}

	if err := processcontrol.Wait(cmd); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("GenerateProjectFiles failed after %s: %w", time.Since(started).Round(time.Millisecond), err)
	}
	if readErr != io.EOF {
		return fmt.Errorf("read GenerateProjectFiles output: %w", readErr)
	}

	logFn("GenerateProjectFiles completed successfully in %s.", time.Since(started).Round(time.Millisecond))
	return nil
}

func projectFileGeneratorCommand(ctx context.Context, enginePath, projectPath, platform, mode string) (*exec.Cmd, error) {
	generator := filepath.Join(enginePath, "Engine", "Build", "BatchFiles", "Linux", "GenerateProjectFiles.sh")
	args := []string{"-project=" + projectPath, "-game"}
	if platform == "windows" {
		switch mode {
		case "", settings.ProjectFilesFast:
			args = append(args, "-CurrentPlatform")
		case settings.ProjectFilesMinimal:
			args = append(args, "-CurrentPlatform", "-NoIntelliSense", "-NoShippingConfigs")
		case settings.ProjectFilesFull:
			args = append(args, "-engine")
		default:
			return nil, fmt.Errorf("unknown project file generation mode %q", mode)
		}

		// Installed engines ship UBT without the source-engine generation batch file.
		generator = filepath.Join(enginePath, "Engine", "Binaries", "DotNET", "UnrealBuildTool", "UnrealBuildTool.exe")
		if info, err := os.Stat(generator); err == nil && !info.IsDir() {
			args = append([]string{"-projectfiles"}, args...)
		} else {
			generator = filepath.Join(enginePath, "Engine", "Build", "BatchFiles", "GenerateProjectFiles.bat")
			// Windows invokes a command interpreter for .bat files. Only the
			// direct UBT executable can safely accept shell metacharacters.
			if strings.ContainsAny(generator+projectPath, "&|<>^%!\"\r\n") {
				return nil, fmt.Errorf("GenerateProjectFiles.bat requires engine and project paths without command shell metacharacters")
			}
		}
	}
	if info, err := os.Stat(generator); err != nil || info.IsDir() {
		return nil, fmt.Errorf("project file generator not found at %s", generator)
	}
	return exec.CommandContext(ctx, generator, args...), nil
}

// BuildProject invokes the UnrealBuildTool to compile the project.
func BuildProject(ctx context.Context, uprojectPath string, logFn func(string, ...any)) error {
	absPath, err := filepath.Abs(uprojectPath)
	if err != nil {
		return fmt.Errorf("invalid project path: %w", err)
	}

	_, enginePath, err := GetEngineVersionFromProject(absPath)
	if err != nil {
		return fmt.Errorf("failed to detect engine: %w", err)
	}

	projectName := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))

	ubtDll := filepath.Join(enginePath, "Engine", "Binaries", "DotNET", "UnrealBuildTool", "UnrealBuildTool.dll")
	if _, err := os.Stat(ubtDll); err != nil {
		return fmt.Errorf("UnrealBuildTool.dll not found at %s", ubtDll)
	}

	dotNetDir := filepath.Join(enginePath, "Engine", "Binaries", "ThirdParty", "DotNet")
	var bundledDotnet string
	_ = filepath.Walk(dotNetDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			name := strings.ToLower(info.Name())
			if name == "dotnet" || name == "dotnet.exe" {
				bundledDotnet = path
				return filepath.SkipDir
			}
		}
		return nil
	})

	dotnetExe := "dotnet"
	if bundledDotnet != "" {
		dotnetExe = bundledDotnet
	}

	platform := "Linux"
	if runtime.GOOS == "windows" {
		platform = "Win64"
	}

	cmd := exec.CommandContext(ctx, dotnetExe, ubtDll, projectName+"Editor", platform, "Development", "-Project="+absPath, "-buildscw")
	hideWindow(cmd)
	cmd.Dir = filepath.Dir(absPath)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout

	if err := processcontrol.Start(cmd); err != nil {
		return fmt.Errorf("build failed to start: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			logFn("%s", line)
		}
	}

	if err := processcontrol.Wait(cmd); err != nil {
		return fmt.Errorf("build failed: %w", err)
	}

	logFn("Build completed successfully.")
	return nil
}

// KillUBT cancels only build process trees started by this installer.
func KillUBT() {
	processcontrol.StopAll()
}

package unreal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProjectFileGeneratorCommand(t *testing.T) {
	const ubt = "Engine/Binaries/DotNET/UnrealBuildTool/UnrealBuildTool.exe"
	const batch = "Engine/Build/BatchFiles/GenerateProjectFiles.bat"
	const linux = "Engine/Build/BatchFiles/Linux/GenerateProjectFiles.sh"
	for _, tc := range []struct {
		name, platform, generator, mode string
		flags                           []string
	}{
		{"Windows default", "windows", ubt, "", []string{"-CurrentPlatform"}},
		{"Windows fast", "windows", ubt, "fast", []string{"-CurrentPlatform"}},
		{"Windows minimal", "windows", ubt, "minimal", []string{"-CurrentPlatform", "-NoIntelliSense", "-NoShippingConfigs"}},
		{"Windows full", "windows", ubt, "full", []string{"-engine"}},
		{"Windows batch fast", "windows", batch, "fast", []string{"-CurrentPlatform"}},
		{"Windows batch minimal", "windows", batch, "minimal", []string{"-CurrentPlatform", "-NoIntelliSense", "-NoShippingConfigs"}},
		{"Windows batch full", "windows", batch, "full", []string{"-engine"}},
		{"Linux ignores Windows settings", "linux", linux, "minimal", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := filepath.Join(t.TempDir(), "Engine With Spaces")
			generator := filepath.Join(engine, filepath.FromSlash(tc.generator))
			if err := os.MkdirAll(filepath.Dir(generator), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(generator, nil, 0755); err != nil {
				t.Fatal(err)
			}
			project := filepath.Join(t.TempDir(), "Project With Spaces", "Sample.uproject")
			cmd, err := projectFileGeneratorCommand(context.Background(), engine, project, tc.platform, tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{generator}
			if tc.generator == ubt {
				want = append(want, "-projectfiles")
			}
			want = append(want, "-project="+project, "-game")
			want = append(want, tc.flags...)
			if !reflect.DeepEqual(cmd.Args, want) {
				t.Fatalf("args = %#v, want %#v", cmd.Args, want)
			}
		})
	}
	if _, err := projectFileGeneratorCommand(context.Background(), t.TempDir(), "Missing.uproject", "windows", "fast"); err == nil {
		t.Fatal("missing generator was accepted")
	}
}

func TestWindowsProjectGeneratorSelection(t *testing.T) {
	engine := t.TempDir()
	project := filepath.Join(engine, "Research & Development", "Game.uproject")
	create := func(path string) string {
		t.Helper()
		file := filepath.Join(engine, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0755); err != nil {
			t.Fatal(err)
		}
		return file
	}
	create("Engine/Build/BatchFiles/GenerateProjectFiles.bat")
	if _, err := projectFileGeneratorCommand(t.Context(), engine, project, "windows", "fast"); err == nil {
		t.Fatal("unsafe batch path accepted")
	}
	ubt := create("Engine/Binaries/DotNET/UnrealBuildTool/UnrealBuildTool.exe")
	cmd, err := projectFileGeneratorCommand(t.Context(), engine, project, "windows", "fast")
	if err != nil || cmd.Path != ubt || cmd.Args[2] != "-project="+project {
		t.Fatalf("expected direct UBT with an intact project path, got %v, %v", cmd, err)
	}
	if _, err := projectFileGeneratorCommand(t.Context(), engine, project, "windows", "-unexpected"); err == nil {
		t.Fatal("invalid Windows generation mode was accepted")
	}
}

// Exercise Windows' native batch argument handling even without an Unreal installation.
func TestWindowsProjectGeneratorBatchPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows batch execution")
	}
	engine := filepath.Join(t.TempDir(), "Engine With Spaces")
	project := filepath.Join(t.TempDir(), "Project With Spaces", "Game.uproject")
	batch := filepath.Join(engine, "Engine", "Build", "BatchFiles", "GenerateProjectFiles.bat")
	if err := os.MkdirAll(filepath.Dir(batch), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(batch, []byte("@echo off\r\necho %~1\r\necho %~2\r\necho %~3\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd, err := projectFileGeneratorCommand(t.Context(), engine, project, "windows", "fast")
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.CombinedOutput()
	if err != nil || strings.ReplaceAll(string(output), "\r\n", "\n") != "-project="+project+"\n-game\n-CurrentPlatform\n" {
		t.Fatalf("batch arguments: %q, err: %v", output, err)
	}
}

func TestGenerateProjectFilesOutput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses a temporary Linux engine registration and shell script")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	engine := filepath.Join(home, "Test Engine")
	project := filepath.Join(home, "Test Project.uproject")
	script := filepath.Join(engine, "Engine/Build/BatchFiles/Linux/GenerateProjectFiles.sh")
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".config/Epic/UnrealEngine/Install.ini"), "[Installations]\n5.8="+engine+"\n")
	write(project, `{"EngineAssociation":"5.8"}`)
	write(script, "#!/bin/sh\nprintf '%s\\n' \"$@\"\nprintf '%0131072d\\n' 0\nprintf 'last line' >&2\n")
	var lines []string
	log := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := GenerateProjectFiles(ctx, project, log); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 6 || lines[1] != "-project="+project || lines[2] != "-game" ||
		len(lines[3]) != 131072 || lines[4] != "last line" || !strings.Contains(lines[5], "successfully in ") {
		t.Fatal("unexpected generation arguments, output or timing")
	}
	write(script, "#!/bin/sh\nexit 17\n")
	if err := GenerateProjectFiles(ctx, project, log); err == nil || !strings.Contains(err.Error(), "exit status 17") {
		t.Fatalf("generator exit code was lost: %v", err)
	}
	write(script, "#!/bin/sh\necho running\nsleep 30\n")
	err := GenerateProjectFiles(ctx, project, func(format string, args ...any) {
		if fmt.Sprintf(format, args...) == "running" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("generator cancellation reported as a build failure: %v", err)
	}
}

// Opt in on a workstation with an installed Unreal engine; ordinary CI needs no engine.
func TestGenerateProjectFilesInstalledEngine(t *testing.T) {
	engine := os.Getenv("GORGEOUS_TEST_ENGINE_PATH")
	if engine == "" || runtime.GOOS != "windows" {
		t.Skip("set GORGEOUS_TEST_ENGINE_PATH to run the native Windows Unreal check")
	}
	base := t.TempDir()
	if testRoot := os.Getenv("GORGEOUS_TEST_PROJECT_ROOT"); testRoot != "" {
		if err := os.MkdirAll(testRoot, 0755); err != nil {
			t.Fatal(err)
		}
		var err error
		base, err = os.MkdirTemp(testRoot, "smoke-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
	}
	root := filepath.Join(base, "Project With Spaces")
	if err := os.MkdirAll(filepath.Join(root, "Source", "InstallerSmoke"), 0755); err != nil {
		t.Fatal(err)
	}
	descriptor, err := json.Marshal(map[string]any{"FileVersion": 3, "EngineAssociation": engine, "Modules": []map[string]string{{"Name": "InstallerSmoke", "Type": "Runtime", "LoadingPhase": "Default"}}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"InstallerSmoke.uproject":                       string(descriptor),
		"Source/InstallerSmoke/InstallerSmoke.Build.cs": "using UnrealBuildTool; public class InstallerSmoke : ModuleRules { public InstallerSmoke(ReadOnlyTargetRules Target) : base(Target) { PublicDependencyModuleNames.AddRange(new string[] {\"Core\", \"CoreUObject\", \"Engine\"}); } }",
		"Source/InstallerSmoke.Target.cs":               "using UnrealBuildTool; public class InstallerSmokeTarget : TargetRules { public InstallerSmokeTarget(TargetInfo Target) : base(Target) { Type = TargetType.Game; DefaultBuildSettings = BuildSettingsVersion.Latest; ExtraModuleNames.Add(\"InstallerSmoke\"); } }",
		"Source/InstallerSmokeEditor.Target.cs":         "using UnrealBuildTool; public class InstallerSmokeEditorTarget : TargetRules { public InstallerSmokeEditorTarget(TargetInfo Target) : base(Target) { Type = TargetType.Editor; DefaultBuildSettings = BuildSettingsVersion.Latest; ExtraModuleNames.Add(\"InstallerSmoke\"); } }",
		"Source/InstallerSmoke/InstallerSmoke.cpp":      "#include \"Modules/ModuleManager.h\"\nIMPLEMENT_PRIMARY_GAME_MODULE(FDefaultGameModuleImpl, InstallerSmoke, \"InstallerSmoke\");\n",
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := GenerateProjectFiles(ctx, filepath.Join(root, "InstallerSmoke.uproject"), t.Logf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "InstallerSmoke.sln")); err != nil {
		t.Fatalf("project solution was not generated: %v", err)
	}
	if os.Getenv("GORGEOUS_TEST_COMPILE_PROJECT") == "1" {
		buildCtx, stopBuild := context.WithTimeout(context.Background(), 10*time.Minute)
		defer stopBuild()
		if err := BuildProject(buildCtx, filepath.Join(root, "InstallerSmoke.uproject"), t.Logf); err != nil {
			t.Fatal(err)
		}
		if !CheckProjectBinaries(filepath.Join(root, "InstallerSmoke.uproject")) {
			t.Fatal("built editor module does not match the engine")
		}
	}
}

package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gorgeous-installer/internal/buildinfo"
	"gorgeous-installer/internal/config"
	"gorgeous-installer/internal/installer"
	"gorgeous-installer/internal/integrationpack"
	"gorgeous-installer/internal/settings"
	"gorgeous-installer/internal/ui"
	"gorgeous-installer/internal/unreal"
)

type cliOptions struct {
	ProjectPath         string
	PackType            string
	PackVersion         string
	EngineVersion       string
	InstallAction       string
	ValidateSHA         bool
	ManifestSHA         string
	SourceDir           string
	InstallZip          string
	ExpectedSHA256      string
	RecompileOnly       bool
	WaitForPID          int
	ReopenProject       bool
	VerifyCompatibility bool
	ExplicitCLIArg      bool
	AutoBuildProject    bool
	RegenerateProject   bool
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "prepare-update" {
		os.Exit(prepareUpdate(os.Args[2:], os.Stdin, os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "deliver" {
		os.Exit(deliver(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "publish" {
		attachDeliveryConsole()
		os.Exit(publish(os.Args[2:]))
	}
	// Mode and CLI flags
	cliMode := flag.Bool("cli", false, "Run in CLI mode")
	guiMode := flag.Bool("gui", false, "Run in GUI mode")
	projectPath := flag.String("project", "", "Path to .uproject file or project directory")
	packType := flag.String("type", "", "Pack type: content, code, hybrid, content-example, project-example, or game-feature-example")
	packVersion := flag.String("version", "", "Pack version to install or validate")
	engineVersion := flag.String("engine-version", "", "Engine version used for pack selection (for install or SHA validation)")
	installAction := flag.String("action", "", "Install action: install, update, or reinstall")
	validateSHA := flag.Bool("validate-sha", false, "Validate a pack manifest or an adjacent download checksum")
	shaFile := flag.String("sha-file", "", "Path to SHA/SHA256 manifest file")
	sourceDir := flag.String("source-dir", "", "Path to custom source files to install instead of embedded pack")
	installZip := flag.String("install-zip", "", "Path to downloaded plugin ZIP update")
	expectedSHA256 := flag.String("expected-sha256", "", "Exact SHA-256 of the update ZIP to verify after the editor exits")
	integration := flag.String("integration-pack", "", "Local Integration Pack ZIP for --target-plugin, --project and --action install, check, remove or reinstall")
	recompileOnly := flag.Bool("recompile-only", false, "Skip file installation and only run UnrealBuildTool")
	waitForPID := flag.Int("wait-for-pid", 0, "Wait for the specified Process ID to terminate before running")
	verifyCompat := flag.Bool("verify-compatibility", false, "Show UI for binary offset mismatch resolution and recompile plugins")
	reopenProject := flag.Bool("reopen-project", false, "Reopen the Unreal Editor project after successful compilation/installation")
	regenerateProject := flag.Bool("regenerate-project", false, "Regenerate project files and recompile plugin")
	showBuildInfo := flag.Bool("version-info", false, "Print build metadata and exit")
	targetPlugin := flag.String("target-plugin", "", "Explicit plugin selected for a ZIP update")
	allowNetwork := flag.Bool("allow-network", false, "Allow HTTPS API access for this invocation")
	offline := flag.Bool("offline", false, "Disable all API access")
	installSelf := flag.Bool("install-self", false, "Install Gorgeous Installer for the current Windows user")
	uninstallSelf := flag.Bool("uninstall-self", false, "Uninstall this user's Gorgeous Installer")
	selfInstallDir := flag.String("self-install-dir", "", "Installation directory for --install-self or --uninstall-self")
	if err := parseInstallerArguments(flag.CommandLine, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *cliMode && *guiMode {
		fmt.Fprintln(os.Stderr, "choose either --cli or --gui")
		os.Exit(2)
	}
	if *expectedSHA256 != "" && strings.TrimSpace(*installZip) == "" {
		fmt.Fprintln(os.Stderr, "--expected-sha256 requires --install-zip")
		os.Exit(2)
	}
	if *installZip != "" && (*integration != "" || *verifyCompat || *recompileOnly || *regenerateProject || *installSelf || *uninstallSelf || (flag.NArg() == 1 && strings.EqualFold(filepath.Ext(flag.Arg(0)), ".zip"))) {
		fmt.Fprintln(os.Stderr, "--install-zip cannot be combined with a second install or project operation")
		os.Exit(2)
	}
	if *projectPath == "" && flag.NArg() == 1 && !strings.EqualFold(filepath.Ext(flag.Arg(0)), ".zip") {
		*projectPath = strings.TrimSpace(flag.Arg(0))
	}
	if *integration != "" && !*guiMode {
		action := *installAction
		if action == "" {
			action = "install"
		}
		if *targetPlugin == "" || *projectPath == "" {
			fmt.Fprintln(os.Stderr, "--integration-pack requires --target-plugin and --project")
			os.Exit(2)
		}
		if err := integrationpack.Run(*integration, *projectPath, *targetPlugin, action); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("Integration Pack %s completed for %s\n", action, *targetPlugin)
		return
	}
	if *installSelf || *uninstallSelf {
		if *installSelf && *uninstallSelf {
			fmt.Fprintln(os.Stderr, "Choose either --install-self or --uninstall-self")
			os.Exit(2)
		}
		appSettings, err := settings.LoadSettings()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if *selfInstallDir != "" {
			appSettings.LocalBinPath = *selfInstallDir
		}
		if *installSelf {
			err = settings.InstallNative(appSettings, buildinfo.Version)
		} else {
			_, err = settings.UninstallNative(appSettings)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *targetPlugin != "" {
		os.Setenv("GORGEOUS_UPDATE_TARGET", *targetPlugin)
	}
	if *allowNetwork {
		os.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	}
	if *offline {
		os.Setenv("GORGEOUS_OFFLINE", "1")
	}

	if *showBuildInfo {
		fmt.Println(buildinfo.Summary())
		return
	}

	// Load configuration from embedded assets
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load configuration: %v\n", err)
		os.Exit(1)
	}
	guiArchive := *integration
	if guiArchive == "" && !*cliMode && flag.NArg() == 1 && strings.EqualFold(filepath.Ext(flag.Arg(0)), ".zip") {
		guiArchive = flag.Arg(0)
	}
	if guiArchive != "" {
		app := ui.NewGUIApp(cfg, false, 0, false, false, false, "", false)
		app.ProjectPath = *projectPath
		app.IntegrationArchive = guiArchive
		app.Run()
		return
	}

	opts := cliOptions{
		ProjectPath:         strings.TrimSpace(*projectPath),
		PackType:            strings.TrimSpace(*packType),
		PackVersion:         strings.TrimSpace(*packVersion),
		EngineVersion:       strings.TrimSpace(*engineVersion),
		InstallAction:       strings.TrimSpace(*installAction),
		ValidateSHA:         *validateSHA,
		ManifestSHA:         strings.TrimSpace(*shaFile),
		SourceDir:           strings.TrimSpace(*sourceDir),
		InstallZip:          strings.TrimSpace(*installZip),
		ExpectedSHA256:      *expectedSHA256,
		RecompileOnly:       *recompileOnly,
		WaitForPID:          *waitForPID,
		ReopenProject:       *reopenProject,
		VerifyCompatibility: *verifyCompat,
		ExplicitCLIArg:      *cliMode,
		RegenerateProject:   *regenerateProject,
	}

	if opts.ProjectPath == "" && len(flag.Args()) > 0 {
		opts.ProjectPath = strings.TrimSpace(flag.Arg(0))
	}

	if opts.InstallZip == "" && opts.ProjectPath != "" && !config.IsExamplePack(cfg.PackType) && !config.IsExamplePack(opts.PackType) {
		unreal.RecreateMissingManifests(opts.ProjectPath)
	}

	hasCLIInputs := opts.ValidateSHA ||
		opts.ProjectPath != "" ||
		opts.PackType != "" ||
		opts.PackVersion != "" ||
		opts.EngineVersion != "" ||
		opts.InstallAction != "" ||
		opts.ManifestSHA != "" ||
		opts.SourceDir != "" ||
		opts.InstallZip != "" ||
		opts.RecompileOnly ||
		opts.VerifyCompatibility ||
		opts.WaitForPID != 0

	if opts.ExplicitCLIArg {
		runCLIMode(cfg, opts)
		return
	}

	if *guiMode {
		runGUIMode(cfg, opts)
		return
	}

	if opts.WaitForPID != 0 || opts.VerifyCompatibility {
		runGUIMode(cfg, opts)
		return
	}

	// Opening a packaged example with a project should show its install UI.
	if config.IsExamplePack(cfg.PackType) && opts.ProjectPath != "" && opts.PackType == "" && opts.PackVersion == "" && opts.EngineVersion == "" && opts.InstallAction == "" {
		runGUIMode(cfg, opts)
		return
	}

	// Double-click or open-with behavior: if the only arg is a .uproject file
	if opts.InstallZip == "" && opts.ProjectPath != "" && strings.HasSuffix(strings.ToLower(opts.ProjectPath), ".uproject") &&
		!config.IsExamplePack(cfg.PackType) && opts.PackType == "" && opts.InstallAction == "" && !opts.RecompileOnly && !opts.VerifyCompatibility {

		if unreal.CheckProjectBinaries(opts.ProjectPath) {
			// Binaries exist, launch project and exit silently
			if err := unreal.OpenProject(opts.ProjectPath); err != nil {
				fmt.Fprintln(os.Stderr, "Error opening project:", err)
				os.Exit(1)
			}
			os.Exit(0)
		}

		// Binaries missing: Boot GUI and instantly show Auto-Build modal
		opts.AutoBuildProject = true
		runGUIMode(cfg, opts)
		return
	}

	if hasCLIInputs {
		runCLIMode(cfg, opts)
	} else {
		runGUIMode(cfg, opts)
	}
}

func runCLIMode(cfg *config.Config, opts cliOptions) {
	fmt.Println("Running in CLI Mode...")

	if opts.InstallZip != "" {
		fmt.Printf("Extracting and applying update from %s...\n", opts.InstallZip)
		if err := installer.ProcessZipUpdateWithChecksum(opts.InstallZip, opts.ProjectPath, opts.WaitForPID, opts.ExpectedSHA256); err != nil {
			fmt.Fprintf(os.Stderr, "Update failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Update successful.")
		if opts.ReopenProject {
			if err := unreal.LaunchUnrealEditorWithFlag(opts.ProjectPath, "RegenerateProjectFiles"); err != nil {
				fmt.Fprintf(os.Stderr, "Failed to reopen project: %v\n", err)
				os.Exit(1)
			}
		}
		return
	}

	if opts.VerifyCompatibility || opts.RegenerateProject {
		if opts.ProjectPath == "" {
			fmt.Fprintln(os.Stderr, "[gorgeous-installer] Error: --project is required for verify-compatibility or regenerate-project")
			os.Exit(1)
		}
		absPath, err := filepath.Abs(opts.ProjectPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[gorgeous-installer] Error resolving project path: %v\n", err)
			os.Exit(1)
		}
		opts.ProjectPath = absPath
		opts.RecompileOnly = true
		opts.VerifyCompatibility = false
		opts.AutoBuildProject = false
		// For RegenerateProject, we don't want to show the UI - just recompile
		runGUIMode(cfg, opts)
		if opts.RegenerateProject {
			os.Exit(0)
		}
		return
	}

	if opts.ValidateSHA {
		runCLISHAValidation(cfg, opts)
		return
	}

	runCLIInstall(cfg, opts)
}

// runVerifyCompatibility was removed because --verify-compatibility now uses the GUI

func runCLIInstall(cfg *config.Config, opts cliOptions) {
	if opts.ProjectPath == "" {
		fmt.Fprintln(os.Stderr, "Error: --project is required for CLI installation")
		os.Exit(1)
	}

	packType := opts.PackType

	if packType == "" {
		packType = cfg.PackType
	}

	fmt.Printf("Starting installation in CLI mode\n")
	fmt.Printf("Project: %s\n", opts.ProjectPath)
	fmt.Printf("Pack Type: %s\n", packType)

	// Validate project path
	absPath, err := filepath.Abs(opts.ProjectPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid project path: %v\n", err)
		os.Exit(1)
	}

	// Determine UE version from uproject
	var ueVersion, enginePath string
	if config.IsExamplePack(packType) {
		ueVersion, enginePath, err = unreal.GetExampleEngineVersion(absPath)
	} else {
		ueVersion, enginePath, err = unreal.GetEngineVersionFromProject(absPath)
	}
	if err != nil && config.IsExamplePack(packType) {
		if opts.EngineVersion != "" {
			ueVersion = opts.EngineVersion
			err = nil
		} else if opts.PackVersion != "" {
			ueVersion = opts.PackVersion
			err = nil
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to determine engine version: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Detected UE Version: %s\n", ueVersion)
	fmt.Printf("Engine Path: %s\n", enginePath)

	effectiveEngineVersion := ueVersion
	if opts.EngineVersion != "" {
		effectiveEngineVersion = opts.EngineVersion
		fmt.Printf("Engine Version Override: %s\n", effectiveEngineVersion)
	}

	selectedPack, selectErr := pickPackVersion(cfg, opts.PackVersion, effectiveEngineVersion)
	if selectErr != nil {
		fmt.Fprintf(os.Stderr, "Failed to select pack version: %v\n", selectErr)
		os.Exit(1)
	}

	if selectedPack == nil {
		fmt.Fprintf(os.Stderr, "No compatible content pack found\n")
		os.Exit(1)
	}

	fmt.Printf("Selected Pack Version: %s\n", selectedPack.Version)

	// Locate Gorgeous plugin
	projectRoot := absPath
	if strings.HasSuffix(strings.ToLower(projectRoot), ".uproject") {
		projectRoot = filepath.Dir(projectRoot)
	}

	pluginPath := ""
	if !config.IsExamplePack(packType) {
		pluginPath, err = unreal.LocatePluginByName(projectRoot, enginePath, cfg.PluginName)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to locate plugin %q: %v\n", cfg.PluginName, err)
		os.Exit(1)
	}

	fmt.Printf("Plugin Path: %s\n", pluginPath)

	// Perform installation
	inst := installer.NewInstaller(pluginPath, packType, selectedPack, cfg.InstallPath, absPath, enginePath)
	inst.SourceDir = opts.SourceDir
	inst.RecompileOnly = opts.RecompileOnly

	action := installer.InstallActionInstall
	if strings.TrimSpace(opts.InstallAction) != "" {
		action, err = parseInstallAction(opts.InstallAction)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Invalid --action value: %v\n", err)
			os.Exit(1)
		}
	} else if plan, planErr := inst.BuildInstallPlan(); planErr == nil {
		action = plan.Action
		fmt.Printf("Detected Action: %s\n", action)
		if action == installer.InstallActionUpdate {
			fmt.Printf("Changed Files: %d\n", len(plan.ChangedFiles))
		}
	}

	inst.SetInstallAction(action)
	fmt.Printf("Running Action: %s\n", action)

	if err := inst.Install(); err != nil {
		fmt.Fprintf(os.Stderr, "Installation failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Installation completed successfully!")
}

func runGUIMode(cfg *config.Config, opts cliOptions) {
	fmt.Println("Starting installer in GUI mode...")
	app := ui.NewGUIApp(cfg, opts.RecompileOnly, opts.WaitForPID, opts.ReopenProject, opts.AutoBuildProject, opts.VerifyCompatibility, opts.InstallZip, opts.RegenerateProject)
	app.ProjectPath = opts.ProjectPath
	app.ExpectedSHA256 = opts.ExpectedSHA256
	app.Run()
}

func runCLISHAValidation(cfg *config.Config, opts cliOptions) {
	var selectedPack *config.PackVersion
	if installer.DownloadForSHA(opts.ManifestSHA) == "" {
		if opts.PackVersion == "" && opts.EngineVersion == "" {
			fmt.Fprintln(os.Stderr, "Pack SHA validation requires --version or --engine-version")
			os.Exit(1)
		}
		var err error
		selectedPack, err = pickPackVersion(cfg, opts.PackVersion, opts.EngineVersion)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to select pack version for SHA validation: %v\n", err)
			os.Exit(1)
		}
	}

	fmt.Printf("Validating SHA in CLI mode\n")
	report, err := installer.ValidateSelectedSHA(selectedPack, opts.ManifestSHA)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SHA validation failed: %v\n", err)
		os.Exit(1)
	}

	if report.Download != "" {
		fmt.Printf("Download: %s\n", report.Download)
	} else {
		fmt.Printf("Pack Version: %s\n", report.PackVersion)
	}
	fmt.Printf("Manifest: %s\n", report.ManifestPath)
	fmt.Printf("Entries: %d\n", report.TotalEntries)
	fmt.Printf("Matched: %d\n", report.MatchedFiles)
	fmt.Printf("Missing: %d\n", len(report.MissingFiles))
	fmt.Printf("Mismatched: %d\n", len(report.Mismatches))

	for _, missing := range report.MissingFiles {
		fmt.Printf("MISSING: %s\n", missing)
	}
	for _, mismatch := range report.Mismatches {
		fmt.Printf("MISMATCH: %s\n", mismatch.FilePath)
	}

	if !report.IsValid() {
		os.Exit(1)
	}

	fmt.Println("SHA validation completed successfully")
}

func parseInstallAction(value string) (installer.InstallAction, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "install":
		return installer.InstallActionInstall, nil
	case "update":
		return installer.InstallActionUpdate, nil
	case "reinstall":
		return installer.InstallActionReinstall, nil
	default:
		return "", fmt.Errorf("expected install, update, or reinstall")
	}
}

func pickPackVersion(cfg *config.Config, requestedVersion, requestedEngineVersion string) (*config.PackVersion, error) {
	if strings.TrimSpace(requestedVersion) != "" {
		return findPackVersion(cfg, requestedVersion)
	}

	if strings.TrimSpace(requestedEngineVersion) != "" {
		selected := selectOptimalPackVersion(cfg, requestedEngineVersion)
		if selected == nil {
			return nil, fmt.Errorf("no compatible pack version found for engine version %s", requestedEngineVersion)
		}

		return selected, nil
	}

	if len(cfg.AvailableVersions) == 0 {
		return nil, fmt.Errorf("no pack versions configured")
	}

	return &cfg.AvailableVersions[0], nil
}

func findPackVersion(cfg *config.Config, version string) (*config.PackVersion, error) {
	trimmed := strings.TrimSpace(version)
	for i := range cfg.AvailableVersions {
		if cfg.AvailableVersions[i].Version == trimmed {
			return &cfg.AvailableVersions[i], nil
		}
	}

	return nil, fmt.Errorf("pack version %s not found", version)
}

func selectOptimalPackVersion(cfg *config.Config, ueVersion string) *config.PackVersion {
	normalizedVersion := ueVersion
	if normalized, err := unreal.NormalizeVersion(ueVersion); err == nil {
		normalizedVersion = normalized
	}

	var bestMatch *config.PackVersion
	foundExact := false

	for _, pv := range cfg.AvailableVersions {
		if pv.Version == normalizedVersion {
			bestMatch = &pv
			foundExact = true
			break
		}
	}

	// If no exact match, check for Universal pack
	if !foundExact {
		for _, pv := range cfg.AvailableVersions {
			if pv.Version == "Universal" {
				bestMatch = &pv
				break
			}
		}
	}

	// If no exact match or Universal, prefer older versions
	if !foundExact && bestMatch == nil && len(cfg.AvailableVersions) > 0 {
		for _, pv := range cfg.AvailableVersions {
			if pv.Version == "Universal" {
				continue
			}
			if isVersionOlder(pv.Version, normalizedVersion) {
				if bestMatch == nil || isVersionOlder(bestMatch.Version, pv.Version) {
					bestMatch = &pv
				}
			}
		}
	}

	return bestMatch
}

func isVersionOlder(v1, v2 string) bool {
	// Simple version comparison (X.X format)
	var v1Major, v1Minor, v2Major, v2Minor int
	fmt.Sscanf(v1, "%d.%d", &v1Major, &v1Minor)
	fmt.Sscanf(v2, "%d.%d", &v2Major, &v2Minor)

	if v1Major != v2Major {
		return v1Major < v2Major
	}
	return v1Minor < v2Minor
}

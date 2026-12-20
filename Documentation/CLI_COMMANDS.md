# Gorgeous Installer CLI Commands

The Gorgeous Installer provides a robust Command Line Interface (CLI) for automation, continuous integration, and advanced users.

## Usage

```bash
gorgeous-installer [flags] [project_path]
gorgeous-installer publish [flags]
gorgeous-installer deliver [flags]
```

By default, the installer attempts to run in GUI mode unless specified otherwise or if executed from an environment without a display.

Flags can appear before or after a positional project. For example, `gorgeous-installer --cli MyGame.uproject` and `gorgeous-installer MyGame.uproject --cli` both select CLI mode for the same project. With `--project`, supply the project path as its value. Use quotes around paths with spaces.

## Available Flags

### Modes
- `--cli`: Force execution in CLI mode. The installer will run headlessly without showing the graphical UI.
- `--gui`: Force execution in GUI mode.
- `--version-info`: Print build metadata (version, commit hash, date) and exit.

### Core Arguments
- `--project <path>`: The absolute or relative path to the `.uproject` file or Unreal project directory. A `project-example` install instead requires an empty destination directory. Can also be passed as the first positional argument.
- `--type <type>`: `content`, `code`, `hybrid`, `content-example`, `project-example`, or `game-feature-example`.
- `--version <version>`: The configured pack version to install or validate (for example `5.7` for a UE 5.7 payload mapping).
- `--engine-version <version>`: Engine version used to select the correct pack (e.g. `5.4`).

### Operations
- `--action <action>`: Defines the installation action. Valid options are `install`, `update`, or `reinstall`.
- `--source-dir <path>`: Use a custom local source directory containing plugin files to install instead of the embedded payloads.
- `--install-zip <path>`: Apply a local plugin-update ZIP to the specified project and explicitly selected `--target-plugin`. This is separate from installer binary self-updates.
- `prepare-update --allow-network --target-plugin <name> --output <absolute-path-to-payload.zip>` prepares a signed editor update in an empty staging directory. Core sends a single JSON object through stdin with `DownloadUrl`, `DownloadToken`, `LatestVersion`, `ChecksumSha256` and `SignatureEd25519`, then closes the pipe. Keep tokens and signed URLs out of arguments and logs. An optional `--api-origin` sets the HTTPS origin used to resolve one-time tokens. Only exit code zero indicates a verified ZIP ready for installation.
- `--expected-sha256 <64 hex digits>` binds `--install-zip` to an independently verified release digest. Both CLI and GUI wait for the editor to exit and hash the same open archive they extract. This flag is required for Publisher hybrid updates with `config.json` and `packs/`. Explicit offline `UpdateInstructions.json` archives can still be applied without it.
- `--recompile-only`: Skip extracting files and exclusively run UnrealBuildTool to compile the plugin binaries for the project.
- `--verify-compatibility`: Opens the GUI mode to resolve binary offset mismatches and initiate a plugin recompile if necessary.
- `--regenerate-project`: Opens the project-file regeneration/recompile workflow.
- `--target-plugin <name>`: Explicitly binds a ZIP update to the intended plugin.

### Network access
- `--allow-network`: Explicitly allow HTTPS API requests for this invocation.
- `--offline`: Disable all API access, overriding network consent.

Network access is off by default. Local installs, SHA validation and compilation do not require API permission.

### Windows self-installation
- `--install-self`: Install for the current user, including a Start Menu shortcut and Installed apps registration.
- `--uninstall-self`: Remove the recorded installation and its owned shell integration.
- `--self-install-dir <directory>`: Override the configured directory for these self-install/uninstall operations.

These operations run before loading embedded pack configuration or initializing network access. They do not enable sign-in autostart or silently replace Windows' protected default-app choice. See [Windows workflows](Windows.md).

### SHA Validation
- `--validate-sha`: Validates selected pack files or one downloaded file in CLI mode.
- `--sha-file <path>`: Selects a pack manifest or a download's adjacent `.sha256` sidecar.

To check a standalone download, point at the sidecar beside its `.exe`, `.zip`, `.tar.gz`, `.tgz`, `.tar.xz`, `.appimage` or extensionless Gorgeous Installer executable. Both hash-only and GNU `sha256sum` sidecars are supported. Standalone checks work without an engine selection.

```sh
gorgeous-installer --offline --cli --validate-sha --sha-file "Downloads/LoadingScreensLab-Manual.zip.sha256"
```

## Prepare a Release

Connect the configured publisher YubiKey and enable developer mode for the active installation. `publish` previews and checks the local build plan by default. See [Publishing](Publishing.md) for the profile format and examples.

| Flag | Effect |
| :--- | :--- |
| `--config <path>` | Select a JSON profile |
| `--build` | Run selected jobs. For remote plugin targets this sends the source and content to each configured SSH host. |
| `--list-platforms` | Show plugin restrictions and per-engine SDK or remote build settings without running jobs |
| `--platforms Windows,Linux` | Override the selection with a comma-separated target list. Win64 and Windows refer to the same target. |
| `--sdk Android=D:/Android/Sdk` | Override a local SDK path for this run |
| `--remote Mac=build-mac` | Select a trusted SSH host for this plugin platform |
| `--remote-root "Mac=/Users/Shared/Epic Games"` | Select the remote engine parent. Use `Mac@5.4` for one engine with any of the three target overrides. |
| `--first <5.x>`, `--last <5.x>` | Override the inclusive plugin engine range |
| `--skip-plugin` | Build only demos and examples |
| `--plugin-only` | Build only the plugin archives |
| `--item <name>` | Build only the named demo or example |
| `--password-stdin` | Read one line from redirected input for a plugin build |

Use a terminal for the hidden plugin ZIP password prompt and confirmation. Use `--password-stdin` with `--build` for automation.

## Deliver Artifacts

`deliver` validates local files and previews their destination keys. Repeat `--file` for several related artifacts. The [release type and action reference](Publishing.md#release-types-and-actions) covers all 14 kinds and the signed registry operations.

```sh
gorgeous-installer deliver --release "Exports/release.json"
gorgeous-installer deliver --file "Exports/Manual.zip" --kind example --plugin GorgeousLoadingscreens
gorgeous-installer deliver --file "Exports/Plugin.zip" --kind encrypted-plugin --plugin GorgeousLoadingscreens
```

For individual public files, choose `--kind demo`, `--kind example` or `--kind encrypted-plugin` to preview the matching public folder. Legacy commands using `--scope public-demo` alone select the demo folder. A prepared release reads each type from its manifest.

For a single file, an adjacent `.sha256` is included when present. For `--scope system`, specify `--version`. For `--scope integration-pack`, specify `--version` and `--pack-id`. To authorize and upload, add both `--upload` and `--allow-network` and enter the PIV Slot 9C PIN at the hidden terminal prompt. `--offline` blocks uploads. The exit code is `0` on success, `1` for I/O or authorization failures and `2` for invalid flags.

### Utility
- `--wait-for-pid <pid>`: Causes the installer to wait until the specified Process ID has terminated before starting. Very useful for updater flows where the caller must exit first.
- `--reopen-project`: Automatically launches the Unreal Editor for the targeted project upon successful compilation or installation.

## Examples

### 1. Headless Installation
Install a specific plugin payload into a project via CLI without showing the UI:
```bash
./gorgeous-installer --cli --action install --engine-version 5.4 --project "C:\UnrealProjects\MyGame\MyGame.uproject"
```

### 2. Validating Pack Integrity
Verify that the downloaded/embedded pack payload matches an external SHA signature file:
```bash
./gorgeous-installer --cli --validate-sha --engine-version 5.4 --sha-file "manifests/release_5.4.sha256"
```

### 3. Recompile Plugin Only
Only re-run UnrealBuildTool to compile the plugin binaries without copying any new payload files, then reopen the project:
```bash
./gorgeous-installer --cli --recompile-only --reopen-project "C:\UnrealProjects\MyGame\MyGame.uproject"
```

### 4. Plugin Update After Editor Exit
Wait for Unreal Editor (e.g. PID 4321) to exit, then apply a plugin update to its selected project/plugin:
```bash
./gorgeous-installer --cli --wait-for-pid 4321 --project "/projects/MyGame/MyGame.uproject" --target-plugin GorgeousCore --install-zip "update_v1.1.0.zip"
```

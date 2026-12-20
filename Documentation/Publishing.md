# Prepare and Deliver an Unreal Release

Use Gorgeous Installer to build a local release from a JSON profile, verify its files and deliver the selected artifacts. Enable developer mode for the active installation and connect the publisher YubiKey with a PIV signing certificate in slot 9C. Open **Publisher → Prepare Plugin for Publishing** to review the plan, build the release and cancel a running build. An existing profile can supply defaults after unlocking. The CLI uses the same developer mode and key requirement for `publish`, including preflight.

## Test against a local API

For the installed Windows application, open **Settings → Developer Settings**. Enable **Enable Developer Mode (Standalone Installer)** and **Use local HTTP API (port 8080)**, then save. For a build running from a plugin checkout use the plugin source developer setting. Keep network consent enabled separately.

Map `api.gorgeous.simsalabim.studio` to `127.0.0.1` and serve the local API on port `8080`. The client checks that the hostname resolves only to loopback addresses and sends API metadata directly to the local port. An invalid mapping stops the request. Disable local HTTP to return to the production API.

**Sign and upload** can still publish to real S3 storage if the local API issues live upload links. The HTTP setting only changes API metadata requests. S3 uploads and signed update downloads require HTTPS.

## Set up the profile

Place a `GorgeousPublish.json` beside your workspace. Relative paths resolve from the profile's directory. The Installer searches the path set in `GORGEOUS_PUBLISH_PROFILE`, then the current directory, then the directory containing the executable. Use `--config` to select a different profile explicitly.

This example builds the plugin for every minor version from UE 5.4 through 5.9, builds a playable demo and runs a Windows-only script for the manual example pack and installer. Replace the paths with your local descriptor, project, script and engine locations. Add Linux to the script entry only when that recipe produces Linux artifacts.

```json
{
  "name": "Gorgeous Loading Screens",
  "slug": "GorgeousLoadingscreens",
  "plugin": "GT_L_E_WorkCopy/Plugins/Gorgeous-Loadingscreen/GorgeousLoadingScreens.uplugin",
  "engineRoot": "D:/UnrealEngine",
  "output": "Exports",
  "first": "5.4",
  "last": "5.9",
  "platforms": ["Windows", "Linux"],
  "items": [
    {
      "name": "GT_L_Startup_Demo",
      "kind": "demo",
      "path": "GT_L_E_WorkCopy/GT_L_E.uproject",
      "engine": "5.4",
      "platforms": ["Windows", "Linux"]
    },
    {
      "name": "LoadingScreensLab",
      "kind": "example",
      "path": "Archive/Recipes/Export-Lab.ps1",
      "engine": "5.4",
      "platforms": ["Windows"],
      "args": ["-Platform", "{platform}", "-OutputDirectory", "{output}"]
    }
  ]
}
```

- `name` labels the release. Set `slug` to `GorgeousLoadingscreens` when you intend to deliver the manifest to the public Loading Screens folder.
- `engineRoot` contains folders named `UE_5.4`, `UE_5.5`, and so on. The plugin matrix includes `first` and `last`. An item's `engine` defaults to `first`.
- `scratch` can move temporary work to a separate directory outside the plugin. `skipPlugin` omits plugin builds. An item with `disabled: true` stays in the profile and is skipped.
- Item `platforms` restricts the profile's platform selection for that item. An item without a restriction uses the profile's platform selection.
- Use a `.uproject` for Unreal's Shipping build or a `.ps1` or `.sh` for a custom recipe. In arguments, `{platform}` is the current target name, `{output}` is that job's staging directory, `{engine}` is the engine directory, `{version}` is its minor version, and `{root}` is the profile directory.
- Have each recipe emit its `.zip`, `.tar.gz` and `.exe` products in `{output}`. The Installer collects those files into `Exports/Demos` or `Exports/Examples` and generates a SHA-256 sidecar for each. Use unique delivery filenames with letters, digits, dots, underscores, plus signs or hyphens.

## Choose plugin platforms

The profile's `platforms` array supplies the initial selection. Selecting a plugin reads its `.uplugin` and the selected Unreal installations. Use **Rescan** after installing an engine component. Open the gear beside a platform to review each engine version and set an override. A blocked profile selection stays visible until you remove it or correct the descriptor.

- The Installer checks `SupportedTargetPlatforms`, `HasExplicitPlatforms`, platform allow and deny lists and their legacy spellings. Runtime modules can target different platforms. The plan names the excluded modules when only part of the plugin can build. An editor helper cannot make a blocked game target available.
- A selected platform must pass the checks for every engine in the range. Narrow the version range for a single-engine test. A preset with Windows and Linux checked will stop if one engine lacks its Linux component.
- Preflight reads engine receipts, SDK metadata and local tool locations. It never runs an SDK script or connects to a remote host. The Windows Linux SDK resolver can acquire the toolchain when the actual build starts. Unreal performs the final compiler, architecture and module checks.
- Standalone UAT packaging does not include external platform extension directories. Use a project-specific recipe when the selected platform requires one. Direct `.uproject` jobs support Windows and Linux. For other demo targets, use a custom script with an explicit platform list.

The following optional profile fields illustrate an Android SDK and a Mac build host. Settings such as `Mac@5.4` take precedence over `Mac`. SDK paths can be relative to the profile. Remote engine roots are absolute paths on the build host.

```json
{
  "sdkPaths": { "Android": "D:/Android/Sdk" },
  "remoteTargets": { "Mac": "build-mac", "Mac@5.4": "ue@legacy-mac:2222" },
  "remoteEngineRoots": { "Mac": "/Users/Shared/Epic Games" }
}
```

### Remote plugin builds

Use an OpenSSH alias or `user@host` with an optional port. A Mac configured in the project's iOS settings is a suggestion. Enter the destination explicitly to use it. Windows targets build on Windows. The publisher uses a Mac for Apple targets and supports remote Linux builds on Linux hosts. Remote settings apply to plugin jobs only.

The workstation needs OpenSSH, a trusted host key and working noninteractive authentication. The remote host needs Bash, Python 3, the matching `UE_5.x` installation and its SDKs. The default engine parent is `/Users/Shared/Epic Games` on macOS and `~/UnrealEngine` on Linux. A locally valid SSH destination still needs a successful build to verify the remote environment.

**Build with SSH** asks you to review the destinations. In the CLI, `--build` authorizes the reviewed hosts. The Installer sends a snapshot of the plugin directory, including source and content, over SSH. Review that directory for private files before building. The remote job runs Unreal's `BuildPlugin` in a temporary directory. The workstation combines the platform products and encrypts the final ZIP. The archive password stays on the workstation. Delivery to S3 is a separate action.

## Preview and build

Run these commands from a terminal with a console-capable Installer, or run the same subcommands through `go run ./cmd/main` in the Installer checkout.

```sh
gorgeous-installer publish --config GorgeousPublish.json
gorgeous-installer publish --config GorgeousPublish.json --build
```

The first command displays selected jobs and preflight checks. Add `--build` after reviewing the profile and its scripts. With Windows and Linux selected, install both targets in each relevant Unreal Engine version. On a Windows host, set `LINUX_MULTIARCH_ROOT` to a matching SDK or provide an optional `sdkScript` in the profile. A PowerShell SDK resolver must expose `Resolve-GorgeousLinuxSdk` and return the SDK root containing `x86_64-unknown-linux-gnu`.

For versioned plugin builds, commit the plugin's source and asset changes before building. The Installer stamps the exported plugin's `VersionName` with the checked-out Git revision and accepts a local descriptor change limited to `VersionName`. It prompts for the password and confirmation without echoing either value. On a build machine with the publisher key connected, redirect one line from your secret provider and add `--password-stdin`. Enter the password in the GUI for a desktop build.

- Plugin archives use names such as `GorgeousLoadingScreens_UE_5.4_Win64+Linux.zip`. Windows UAT can produce the precompiled Linux game target. To include native Linux editor modules, set `GORGEOUS_LINUX_ENGINE_ROOT` to the parent of the Linux engine installations accessible from WSL.
- A demo or example `.uproject` produces a `-Windows.zip` or `-Linux.tar.gz` archive. The configured scripts can also emit manual packs, source archives and installers.
- The release manifest `release.json` lists the finished artifacts and sidecars with their sizes and digests.

Use the [CLI command reference](CLI_COMMANDS.md) for per-platform, per-engine and per-item overrides.

## Review and deliver

Start with a local preview. The Installer checks the files against the manifest and shows their destination keys.

```sh
gorgeous-installer deliver --release Exports/release.json
```

When the release and its destinations are ready, submit explicitly.

```sh
gorgeous-installer deliver --release Exports/release.json --upload --allow-network
```

Approve the entire prepared upload with one YubiKey signature from PIV Slot 9C. Enter the PIN at the hidden terminal prompt. The API authorizes the reviewed keys and the Installer uploads each file directly to S3. For Loading Screens, the startup demo goes to `public/demos/GorgeousLoadingscreens/`, the Lab to `public/examples/GorgeousLoadingscreens/` and the encrypted plugin ZIPs to `public/plugins/GorgeousLoadingscreens/`. Each checksum goes beside its file.

To preview a single private artifact with its adjacent checksum, specify its destination scope and version.

```sh
gorgeous-installer deliver --file "Exports/System-Payload.zip" --scope system --plugin GorgeousCore --version GT-C-1-Beta-1-General
gorgeous-installer deliver --file "Exports/Integration-Pack.zip" --scope integration-pack --plugin GorgeousCore --pack-id Integration-Pack --version 1.0.0
```

## Release types and actions

**Deliver files** uploads files to the destinations shown in the preview. **Updates → Register files** registers a version using files already in storage or uploads new files before registration. Open **Manage releases** to review the inventory and start an update.

| Destination | Supported kinds | Additional selection |
| --- | --- | --- |
| `public/demos/<slug>/` | `demo` | Public folder name |
| `public/examples/<slug>/` | `example`, `content-example`, `project-example`, `game-feature-example` | Public folder name |
| `public/plugins/<slug>/` | `encrypted-plugin` | Public folder name and a ZIP with every file AES-encrypted |
| `systems/<plugin>/v<version>/` | `system`, `content`, `code`, `hybrid`, `plugin-update`, `installer-source`, `installer-binary` | The installer identifiers are `GorgeousInstaller-Source` and `GorgeousInstaller-Bin` |
| `integration-packs/<plugin>/<pack-id>/v<version>/` | `integration-pack` | Owning plugin and pack identifier |

Public keys are shared across versions. Use unique filenames if you need to keep earlier public downloads available. Identifiers and file names start with a letter or digit and use letters, digits, periods, underscores, plus signs and hyphens. Avoid consecutive periods and trailing periods.

Repeat `--file` to deliver or register multiple related files. With `--release`, omit `--kind` to select the entire prepared inventory, or choose a public type. The Installer maps the manifest type `plugin` to `encrypted-plugin`. Selecting an example subtype applies that label to generic example entries. The profile supplies the slug for prepared releases. Select private types by file.

For a mixed inventory, `--action update` requests one signature for the whole upload and a separate signature for each release type during registration. If registration fails after delivery, check `--action list` for the affected type and use `--action register` to finish without sending the files again.

### Browse and update a release

1. Open **Publisher → Manage releases** and choose **Load inventory**. Approve once with your YubiKey to load registered versions and public files. Searching, filtering and opening details use the loaded inventory.
2. Select **Registered**, **S3 only** or **Update service**. Narrow the results by release type or search for a filename, version, plugin or SHA-256. Select a row to inspect the available metadata. A public file can appear before registration. The S3 listing alone supplies no verified version or SHA-256.
3. Right-click a row or use **…** in the details panel to choose the next action.

| Source | Action | Result |
| --- | --- | --- |
| Registered | **Update release…** | Opens the registration form for this stream with **Upload and register** selected. Choose the new version and files. |
| Registered | **Register existing files…** | Verifies the local files against objects already in storage and records the version. |
| S3 only | **Register from S3…** | Register the existing public file and its matching checksum directly from storage. |
| S3 only | **Register from local files…** | Select matching local files and enter the version. This appears as **Register files…** when direct registration is unavailable. |
| S3 only | **Upload and register…** | Replaces the selected destinations before registering a version. |
| Update service | **Build update…** | Opens the publishing workflow for the catalog used by installed clients. |

Use **Make current…** to promote a registered version or **Remove registration…** to retire it while retaining the stored files. Changes to the registry leave the installed clients' update feed unchanged.

### Register public files directly from S3

1. In **Manage releases**, load a complete inventory and open **S3 only**. For one file, right-click the row and choose **Register from S3…**. For a batch, choose **Select files**, mark the rows and choose **Register selected**.
2. Enter the version for this batch. If the selection includes examples, choose their type. Start a separate batch for a different version or example type. **Select visible** respects your filters and keeps earlier selections. Each matching `.sha256` file is included automatically and counts toward the limit of 64 objects.
3. Review the S3 keys, sizes and SHA-256 digests returned by the API. Approve the complete selection once with your YubiKey. No local files or new uploads are required.

The API rechecks each object before registration. Existing files in the chosen version are retained. The batch cannot replace a conflicting file or change which version is current. To publish different bytes, use a new version and a unique public filename.

The inventory authorization lasts 15 minutes. Refresh the inventory if it expires or a file changes. If a listing is incomplete, storage is unavailable or S3 lacks a full SHA-256 for a file, direct registration cannot proceed. Check the affected objects before retrying.

### Register using local files

Choose **Preview paths** in the registration form and verify all destinations, sizes and checksums. **Upload and register** needs two approvals for one release type. The first authorizes the upload, the second the registration.

When a matching local `release.json` is selected, the browser fills in the local files for the entire selected registration or the public file and its checksum. If any file is missing, choose the files manually. Always review the list before signing, especially when several UE builds belong to one registration.

The update service lists each version separately. **Edit details…** is available on the latest version. If another version was published after loading the list, refresh before saving. Building an installer update selects the matching binary or source payload.

### Register and promote from the command line

These commands preview operations on an integration pack. Review the keys and metadata, then append `--apply --allow-network` for a signed operation. The `register` action verifies the existing object size and checksum. The `update` action uploads the selected file before registration. Both accept `--release` for a prepared set of public files.

```sh
gorgeous-installer deliver --action list --kind integration-pack --plugin GorgeousCore --pack-id Interaction
gorgeous-installer deliver --action register --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.0 --file Interaction.zip
gorgeous-installer deliver --action update --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.1 --file Interaction.zip
gorgeous-installer deliver --action promote --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.1
gorgeous-installer deliver --action delete --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.0
```

## Send smaller updates

Open **Publisher → Updates → Build from source → Publish an update**. Leave **Force full ZIP** off for automatic selection. Publish a new version of the same system from the same machine. The progress log shows the chosen upload, its size and the savings for a patch.

1. The first successful full upload saves a local copy of the exact ZIP for that API and system. The update service advertises its latest eligible full version and SHA-256 digest.
2. When the local copy matches, the publisher compares the ZIP bytes. It sends a binary patch only if it saves more than 10% and both archives fit the 2 GiB limit. A missing cache, an older API or a large rewrite selects a full ZIP automatically.
3. The service reads the base and patch, reconstructs the ZIP in temporary storage and checks its SHA-256 before making a patch release visible. Only the patch needs a new object in S3. Keep the original ZIP while any version uses it.

Every patch uses one complete base. You can skip intermediate releases. To start a new base, select **Force full ZIP** and publish a fresh version. A failed verification leaves the patch unpublished. Check the version in **Update service** before retrying an interrupted upload.

For a patch release, clients must support `GTD1`. The Installer advertises this with `X-Gorgeous-Delta: GTD1` during its update check. The signed `delta.json` URL identifies the release. The Installer downloads the signed patch directly from S3 and reconstructs the ZIP locally. If the cached base is missing or damaged, it also downloads the signed base from S3. Without access to a user cache, it can still complete the update in temporary storage.

An invalid signature, damaged patch or incorrect reconstructed ZIP stops the update. The service does not provide a complete ZIP for a patch release. HTTP 406 means the client needs a manual upgrade before it can apply this release. Releases published as complete ZIPs still download normally.

Clearing `GorgeousInstaller/deltas` in your user cache removes the local copies, including publisher ZIPs that may contain private source code.

This applies to the update service. **Deliver files**, artifact registry uploads and public downloads, including encrypted plugin exports, continue to use complete files.

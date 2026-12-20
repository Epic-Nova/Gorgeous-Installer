# Prepare and Deliver an Unreal Release

Use Gorgeous Installer to build a local release from a JSON profile, verify its files and deliver the selected artifacts. Enable developer mode for the active installation and connect the publisher YubiKey with a PIV signing certificate in slot 9C. Open **Publisher → Prepare Plugin for Publishing** to review the plan, build the release and cancel a running build. An existing profile can supply defaults after unlocking. The CLI uses the same developer mode and key requirement for `publish`, including preflight.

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

## Preview and build locally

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

The upload requires the publisher's YubiKey signature from PIV Slot 9C. Supply the PIN at the hidden terminal prompt. The API authorizes the reviewed S3 keys and the Installer uploads directly to them. The public Loading Screens release targets `public/demos/GorgeousLoadingscreens/`. Use the separate system and integration pack scopes for private delivery.

To preview a single private artifact with its adjacent checksum, specify its destination scope and version.

```sh
gorgeous-installer deliver --file "Exports/System-Payload.zip" --scope system --plugin GorgeousCore --version GT-C-1-Beta-1-General
gorgeous-installer deliver --file "Exports/Integration-Pack.zip" --scope integration-pack --plugin GorgeousCore --pack-id Integration-Pack --version 1.0.0
```

## Release types and actions

**Deliver files** sends the selected files to their reviewed destinations. **Updates** registers files already in storage or uploads them before registration. **Manage releases** lists versions and lets you promote or retire a registration. Retiring a version leaves the stored files in place. Use the same kind, plugin identifier and pack identifier throughout each workflow.

| Destination | Supported kinds | Additional selection |
| --- | --- | --- |
| `public/demos/<slug>/` | `demo`, `example`, `encrypted-plugin`, `content-example`, `project-example`, `game-feature-example` | Public folder name |
| `systems/<plugin>/v<version>/` | `system`, `content`, `code`, `hybrid`, `plugin-update`, `installer-source`, `installer-binary` | The installer identifiers are `GorgeousInstaller-Source` and `GorgeousInstaller-Bin` |
| `integration-packs/<plugin>/<pack-id>/v<version>/` | `integration-pack` | Owning plugin and pack identifier |

Public keys are shared across versions. Use unique filenames if you need to keep earlier public downloads available. Identifiers and file names start with a letter or digit and use letters, digits, periods, underscores, plus signs and hyphens. Avoid consecutive periods and trailing periods.

Repeat `--file` to deliver or register multiple related files. With `--release`, omit `--kind` to select the entire prepared inventory, or choose `demo`, `encrypted-plugin` or `example`. Selecting an example subtype applies that label to the inventory's example entries. The profile supplies the slug for prepared releases. Select private types by file.

**Registered files** manages the signed artifact registry. **Update service** manages the existing catalog used by installed clients. Making an artifact current in the registry keeps those client feeds unchanged.

These commands preview operations on an integration pack. Review the keys and metadata, then append `--apply --allow-network` for a signed operation. The `register` action verifies the existing object size and checksum. The `update` action uploads the selected file before registration. Both accept `--release` for a prepared set of public files.

```sh
gorgeous-installer deliver --action list --kind integration-pack --plugin GorgeousCore --pack-id Interaction
gorgeous-installer deliver --action register --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.0 --file Interaction.zip
gorgeous-installer deliver --action update --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.1 --file Interaction.zip
gorgeous-installer deliver --action promote --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.1
gorgeous-installer deliver --action delete --kind integration-pack --plugin GorgeousCore --pack-id Interaction --version 1.0
```

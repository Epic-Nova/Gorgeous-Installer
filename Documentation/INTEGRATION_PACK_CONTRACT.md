# Integration Pack Installer Contract

Integration Packs are optional installer executables that extend one or more Gorgeous systems. They are not the same as the website's **Integrates With** relationships, which describe optional interoperability and never imply an installation prerequisite.

## Required package metadata

Each published pack must provide:

- stable pack ID, display name, owner plugin, description, and pack version;
- every extended system ID;
- hard requirements as stable system IDs plus an optional minimum version;
- optional integration IDs separately from hard requirements;
- supported Unreal Engine versions;
- installer executable URL, signature URL, file size, release date, and documentation URL.

Publishing must reject duplicate IDs, unknown system IDs, empty extension targets, a requirement on the pack itself, unsupported engine/version combinations, or an `available` release without both a real installer artifact and its verification metadata.

## Installation behavior

1. Resolve the project and installed-system inventory without changing files.
2. Validate every hard requirement and minimum version before extraction, copying, descriptor edits, or project regeneration.
3. If requirements are satisfied, a relevant system installer may offer or automatically include the pack. Automatic installation must use the same validation and transaction path as manual installation.
4. The website must continue to offer the pack's executable for manual installation.
5. If a requirement is missing, manual or automatic installation must stop before any change and show one clear error listing every missing or incompatible system, its required version, and the detected state.
6. Verification, install, and rollback failures must return a non-zero exit status, preserve the previous project state, and identify the pack and failed stage in the error.

The website catalogue is the discovery surface; the GT Installer remains authoritative for preflight validation, installation, rollback, and actionable errors.

## Building and exercising the source pack offline

The source publisher discovers `SystemManifest.json` inside the owning plugin. `PackType` is `integration-pack`. `SystemId` is the stable **pack** ID, `PluginName` identifies the owner, and `Requirements` contains the separate system IDs and their providing plugin names. Each `PayloadPaths` entry is relative to the owning plugin descriptor. The Entertaining manifest lives under `Source/GorgeousEntertainingSystemIntegrations/Public/InteractionFoundation/`.

```powershell
go run ./cmd/builder -type integration-pack -path $manifest -output $out
$archive = Join-Path $out 'EntertainingInteractionFoundation.zip'
gorgeous-installer --integration-pack $archive --target-plugin GorgeousEntertaining --project $project --action install
gorgeous-installer --integration-pack $archive --target-plugin GorgeousEntertaining --project $project --action check
gorgeous-installer --integration-pack $archive --target-plugin GorgeousEntertaining --project $project --action remove
gorgeous-installer --integration-pack $archive --target-plugin GorgeousEntertaining --project $project --action reinstall
```

The builder includes the declared payloads of required systems from the same project's plugins. The publisher's **Pack Update → Offline Publish** uses the same builder for a typed integration manifest. A thin archive built with `-without-requirements` requires all systems to be present in the destination project. An unmet version requirement, missing owner plugin or unsupported engine fails preflight.

On Windows, start the graphical Gorgeous Installer next to the ZIP. When it finds a single Integration Pack ZIP beside the executable, it opens the **Packs** page with its owner, version and required systems. Choose the `.uproject` and click **Install**. Use **Packs → Open ZIP…** to select a different archive, or drop the ZIP onto the installer executable. **Check**, **Reinstall** and **Remove** use the same local transaction as the CLI.

The installer installs the source payload into existing project plugins. It resolves a missing system from the archive and keeps an already installed, compatible system. With Entertaining, removing the pack removes the interaction event runtime, picker and their tests. The two module shells and Gorgeous Core's Interaction Foundation remain available. Rebuild the editor target after changing a source pack to load the new module contents. The locally built ZIP is the input artifact for verification and release preparation. The public download entry requires the signed installer and release metadata listed above.

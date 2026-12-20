package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"golang.org/x/term"
	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publisheraccess"
	"gorgeous-installer/internal/publishing"
	"gorgeous-installer/internal/settings"
)

type deliveryOptions struct {
	kind, action                          string
	apply                                 bool
	release, scope, plugin, version, pack string
	files                                 []string
	upload, allowNetwork, offline         bool
}

type deliverySigner func(string) (string, error)

var attachDeliveryConsole = func() {}

func deliver(args []string) int {
	attachDeliveryConsole()
	cfg, err := settings.LoadSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot read API preferences:", err)
		return 1
	}
	api.ConfigureLocalHTTP(publisheraccess.Enabled(cfg), cfg.ForceHTTP)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var sign deliverySigner
	if deliveryPIVAvailable && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
		sign = signDeliveryChallenge
	}
	return runDelivery(ctx, args, os.Stdout, os.Stderr, sign)
}

// An update has two explicit steps, delivery and then registration. The second
// signature is requested only after every object was accepted by storage.
func (opt deliveryOptions) plan() ([]api.ReleaseAction, error) {
	base := api.ReleaseAction{Action: opt.action, Scope: opt.scope, Plugin: opt.plugin, Kind: opt.kind, Version: opt.version, PackID: opt.pack}
	if base.Action == "update" {
		base.Action = "register"
	}
	if opt.release == "" {
		for _, path := range opt.files {
			files, err := api.NewUploadArtifacts(path)
			if err != nil {
				return nil, err
			}
			base.Artifacts = append(base.Artifacts, files...)
		}
		return []api.ReleaseAction{base}, nil
	}
	r, err := publishing.LoadRelease(opt.release)
	if err != nil {
		return nil, err
	}
	base.Plugin, base.Scope = r.Slug, "public-demo"
	// A prepared suite can contain several release types in the same folder.
	// Preserve each type on the registry, including its matching sidecars.
	indices := map[string]int{}
	var groups []api.ReleaseAction
	for _, a := range r.Artifacts {
		kind := a.Kind
		if kind == "plugin" {
			kind = "encrypted-plugin"
		}
		if opt.kind != "" {
			if kind == "example" && (opt.kind == "content-example" || opt.kind == "project-example" || opt.kind == "game-feature-example") {
				kind = opt.kind
			}
			if kind != opt.kind {
				continue
			}
		} else if opt.action == "deliver" {
			kind = ""
		}
		i, ok := indices[kind]
		if !ok {
			i = len(groups)
			indices[kind] = i
			base.Kind = kind
			groups = append(groups, base)
		}
		groups[i].Artifacts = append(groups[i].Artifacts, api.UploadArtifact{
			Path: filepath.Join(filepath.Dir(opt.release), filepath.FromSlash(a.Path)),
			Name: filepath.Base(a.Path), Size: a.Size, SHA256: a.SHA256,
		})
	}
	if len(groups) == 0 {
		return nil, errors.New("release manifest contains no files of the selected kind")
	}
	return groups, nil
}

func (opt *deliveryOptions) validate() error {
	needsFile := false
	switch opt.action {
	case "deliver", "register", "update":
		needsFile = true
	case "list", "promote", "delete":
	default:
		return errors.New("unknown delivery action")
	}
	if opt.action == "deliver" && opt.apply || opt.action != "deliver" && opt.upload {
		return errors.New("use --upload for delivery or --apply for registry actions")
	}
	if needsFile && (opt.release == "") == (len(opt.files) == 0) {
		return errors.New("choose exactly one of --release or --file")
	}
	if !needsFile && (opt.release != "" || len(opt.files) != 0) {
		return errors.New("this action does not take files")
	}
	if opt.release != "" {
		if opt.scope != "" || opt.plugin != "" || opt.kind != "" && api.ReleaseScope(opt.kind) != "public-demo" || opt.pack != "" || opt.version != "" && opt.action == "deliver" {
			return errors.New("a prepared release supplies its own public destinations. Remove the file-specific flags")
		}
		return nil
	}
	if opt.kind != "" {
		inferred := api.ReleaseScope(opt.kind)
		if inferred == "" || opt.scope != "" && inferred != opt.scope {
			return errors.New("invalid or conflicting release kind and scope")
		}
		opt.scope = inferred
		identity := api.ReleaseAction{Action: "list", Scope: opt.scope, Kind: opt.kind, Plugin: opt.plugin, PackID: opt.pack}
		if err := api.ValidateReleaseAction(identity); err != nil {
			return err
		}
	} else if opt.action != "deliver" {
		return errors.New("registry actions require --kind")
	}
	if opt.action == "deliver" {
		input := api.ReleaseUpload{Scope: opt.scope, Plugin: opt.plugin, Version: opt.version, PackID: opt.pack}
		for _, path := range opt.files {
			if _, err := api.ReleaseUploadKey(input, filepath.Base(path)); err != nil {
				return err
			}
		}
	}
	return nil
}

func previewDelivery(out io.Writer, action string, groups []api.ReleaseAction) error {
	for _, in := range groups {
		if err := api.CheckReleaseFiles(in); err != nil {
			return err
		}
		if in.Action != "deliver" {
			if err := api.ValidateReleaseAction(in); err != nil {
				return err
			}
		} else if len(in.Artifacts) < 1 || len(in.Artifacts) > 64 {
			return errors.New("select 1 to 64 release files")
		}
		fmt.Fprintf(out, "Delivery preview   %s   %s   %s   %s   %d files\n", action, in.Scope, in.Kind, in.Plugin, len(in.Artifacts))
		if in.Version != "" || in.PackID != "" {
			fmt.Fprintf(out, "Version %s   Pack %s\n", in.Version, in.PackID)
		}
		if action == "delete" {
			fmt.Fprintln(out, "Retire registry metadata and retain the stored files.")
		}
		if action == "update" {
			fmt.Fprintln(out, "Upload the files, then register their verified hashes. A separate signature is required for each step.")
		}
		for _, a := range in.Artifacts {
			key, err := api.ReleaseUploadKey(in.Upload(), a.Name)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s\n  %s\n  %d bytes   SHA-256 %s\n", key, a.Path, a.Size, a.SHA256)
		}
	}
	return nil
}

func executeDelivery(ctx context.Context, action string, groups []api.ReleaseAction, out, diagnostic io.Writer, sign deliverySigner) error {
	for _, in := range groups {
		if action == "deliver" || action == "update" {
			fmt.Fprintf(diagnostic, "Authorize delivery of %s %s\n", in.Plugin, in.Kind)
			err := api.UploadRelease(ctx, in.Upload(), sign, func(name string, sent, total int64) {
				if sent == 0 {
					fmt.Fprintf(diagnostic, "Sending %s (%d bytes)\n", name, total)
				}
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Uploaded %d files.\n", len(in.Artifacts))
		}
		if action == "deliver" {
			continue
		}
		fmt.Fprintf(diagnostic, "Authorize %s for %s %s\n", in.Action, in.Plugin, in.Kind)
		records, err := api.ManageRelease(ctx, in, sign)
		if err != nil {
			if action == "update" {
				return fmt.Errorf("files uploaded but registry update unconfirmed. Check --action list before retrying --action register: %w", err)
			}
			return err
		}
		fmt.Fprintf(out, "Registry %s completed. %d versions.\n", in.Action, len(records))
		for _, r := range records {
			fmt.Fprintf(out, "%s %s %s   current=%t\n", r.Plugin, r.Kind, r.Version, r.Current)
			for _, a := range r.Artifacts {
				fmt.Fprintf(out, "  %s   %d bytes   %s\n", a.Key, a.Size, a.SHA256)
			}
		}
	}
	return nil
}

func runDelivery(ctx context.Context, args []string, out, diagnostic io.Writer, sign deliverySigner) int {
	var opt deliveryOptions
	flags := flag.NewFlagSet("deliver", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	flags.StringVar(&opt.action, "action", "deliver", "deliver, list, register, update (upload and register), promote, or delete (metadata only)")
	flags.StringVar(&opt.kind, "kind", "", "Release kind, implying a scope. Examples include integration-pack, plugin-update, installer-binary and demo")
	flags.BoolVar(&opt.apply, "apply", false, "Execute a registry action after its preview, including uploads for update")
	flags.StringVar(&opt.release, "release", "", "Prepared public release.json with SHA-256 sidecars")
	flags.Func("file", "ZIP, EXE, TAR.GZ or SHA-256 sidecar. Repeat for multiple files", func(path string) error {
		if path == "" {
			return errors.New("file path is empty")
		}
		opt.files = append(opt.files, path)
		return nil
	})
	flags.StringVar(&opt.scope, "scope", "", "File destination (public-demo, system or integration-pack)")
	flags.StringVar(&opt.plugin, "plugin", "", "Plugin identifier for --file")
	flags.StringVar(&opt.version, "version", "", "Registry version or private upload version")
	flags.StringVar(&opt.pack, "pack-id", "", "Integration pack identifier")
	flags.BoolVar(&opt.upload, "upload", false, "Upload the previewed files using the publisher PIV key")
	flags.BoolVar(&opt.allowNetwork, "allow-network", false, "Allow API access and HTTPS uploads for this invocation")
	flags.BoolVar(&opt.offline, "offline", false, "Block all network requests")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(diagnostic, "Unexpected arguments. Use deliver --help.")
		return 2
	}
	if err := opt.validate(); err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	groups, err := opt.plan()
	if err == nil {
		err = previewDelivery(out, opt.action, groups)
	}
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 1
	}
	if !opt.upload && !opt.apply {
		flag := "--apply"
		if opt.action == "deliver" {
			flag = "--upload"
		}
		fmt.Fprintf(out, "Preview only. To proceed, add %s --allow-network in an interactive terminal.\n", flag)
		return 0
	}
	if opt.offline || os.Getenv("GORGEOUS_OFFLINE") == "1" || (!opt.allowNetwork && os.Getenv("GORGEOUS_ALLOW_NETWORK") != "1") {
		fmt.Fprintln(diagnostic, "Upload disabled. Enable HTTPS with --allow-network and turn off offline mode.")
		return 1
	}
	if sign == nil {
		fmt.Fprintln(diagnostic, "Upload requires a PIV-enabled build and an interactive terminal with hidden PIN input.")
		return 1
	}
	if opt.allowNetwork {
		previous, ok := os.LookupEnv("GORGEOUS_ALLOW_NETWORK")
		if err := os.Setenv("GORGEOUS_ALLOW_NETWORK", "1"); err != nil {
			fmt.Fprintln(diagnostic, err)
			return 1
		}
		defer func() {
			if ok {
				os.Setenv("GORGEOUS_ALLOW_NETWORK", previous)
			} else {
				os.Unsetenv("GORGEOUS_ALLOW_NETWORK")
			}
		}()
	}
	if err := executeDelivery(ctx, opt.action, groups, out, diagnostic, sign); err != nil {
		fmt.Fprintln(diagnostic, err)
		return 1
	}
	return 0
}

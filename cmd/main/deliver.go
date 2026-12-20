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
	"gorgeous-installer/internal/publishing"
)

type deliveryOptions struct {
	release, file, scope, plugin, version, pack string
	upload, allowNetwork, offline               bool
}

type deliverySigner func(string) (string, error)

var attachDeliveryConsole = func() {}

func deliver(args []string) int {
	attachDeliveryConsole()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var sign deliverySigner
	if deliveryPIVAvailable && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
		sign = signDeliveryChallenge
	}
	return runDelivery(ctx, args, os.Stdout, os.Stderr, sign)
}

func (opt deliveryOptions) plan() (api.ReleaseUpload, error) {
	var in api.ReleaseUpload
	if opt.release != "" {
		r, err := publishing.LoadRelease(opt.release)
		if err != nil {
			return in, err
		}
		in.Plugin, in.Scope = r.Slug, "public-demo"
		for _, a := range r.Artifacts {
			in.Artifacts = append(in.Artifacts, api.UploadArtifact{
				Path: filepath.Join(filepath.Dir(opt.release), filepath.FromSlash(a.Path)),
				Name: filepath.Base(a.Path), Size: a.Size, SHA256: a.SHA256,
			})
		}
	} else {
		in.Scope, in.Plugin, in.Version, in.PackID = opt.scope, opt.plugin, opt.version, opt.pack
		files, err := api.NewUploadArtifacts(opt.file)
		if err != nil {
			return in, err
		}
		in.Artifacts = files
	}
	if len(in.Artifacts) < 1 || len(in.Artifacts) > 64 {
		return in, errors.New("select 1 to 64 release files")
	}
	return in, nil
}

func runDelivery(ctx context.Context, args []string, out, diagnostic io.Writer, sign deliverySigner) int {
	var opt deliveryOptions
	flags := flag.NewFlagSet("deliver", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	flags.StringVar(&opt.release, "release", "", "Prepared public release.json with SHA-256 sidecars")
	flags.StringVar(&opt.file, "file", "", "Single ZIP, EXE, TAR.GZ or SHA-256 sidecar")
	flags.StringVar(&opt.scope, "scope", "", "File destination (public-demo, system or integration-pack)")
	flags.StringVar(&opt.plugin, "plugin", "", "Plugin identifier for --file")
	flags.StringVar(&opt.version, "version", "", "Private version for system and integration-pack")
	flags.StringVar(&opt.pack, "pack-id", "", "Integration pack identifier")
	flags.BoolVar(&opt.upload, "upload", false, "Upload the previewed files using the publisher PIV key")
	flags.BoolVar(&opt.allowNetwork, "allow-network", false, "Allow HTTPS for this invocation")
	flags.BoolVar(&opt.offline, "offline", false, "Block all network requests")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || (opt.release == "") == (opt.file == "") {
		fmt.Fprintln(diagnostic, "Choose exactly one of --release or --file. Use deliver --help for details.")
		return 2
	}
	if opt.release != "" && (opt.scope != "" || opt.plugin != "" || opt.version != "" || opt.pack != "") {
		fmt.Fprintln(diagnostic, "A prepared release supplies its own public destinations. Remove the file-specific flags.")
		return 2
	}
	if opt.file != "" {
		input := api.ReleaseUpload{Scope: opt.scope, Plugin: opt.plugin, Version: opt.version, PackID: opt.pack}
		if _, err := api.ReleaseUploadKey(input, filepath.Base(opt.file)); err != nil {
			fmt.Fprintln(diagnostic, err)
			return 2
		}
	}
	in, err := opt.plan()
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 1
	}
	fmt.Fprintf(out, "Delivery preview   %s   %d files\n", in.Scope, len(in.Artifacts))
	for _, a := range in.Artifacts {
		key, err := api.ReleaseUploadKey(in, a.Name)
		if err != nil {
			fmt.Fprintln(diagnostic, err)
			return 1
		}
		fmt.Fprintf(out, "%s\n  %s\n  %d bytes   SHA-256 %s\n", key, a.Path, a.Size, a.SHA256)
	}
	if !opt.upload {
		fmt.Fprintln(out, "Preview only. To deliver, add --upload --allow-network in an interactive terminal.")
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
	err = api.UploadRelease(ctx, in, sign, func(name string, sent, total int64) {
		if sent == 0 {
			fmt.Fprintf(diagnostic, "Sending %s (%d bytes)\n", name, total)
		}
	})
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 1
	}
	fmt.Fprintf(out, "Uploaded %d files.\n", len(in.Artifacts))
	return 0
}

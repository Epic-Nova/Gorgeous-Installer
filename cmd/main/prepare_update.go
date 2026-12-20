package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/updater"
)

// Unreal passes the signed release on stdin. The command line, progress pipe
// and error paths must never expose one-use tokens or signed URLs.
func prepareUpdate(args []string, input io.Reader, progress io.Writer) int {
	flags := flag.NewFlagSet("prepare-update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	output := flags.String("output", "", "Destination payload.zip in an empty staging directory")
	plugin := flags.String("target-plugin", "", "Selected Unreal plugin")
	origin := flags.String("api-origin", strings.TrimSuffix(api.BaseURL, "/api/v1"), "Trusted HTTPS origin for one-use tokens")
	allow := flags.Bool("allow-network", false, "Allow HTTPS for this invocation")
	offline := flags.Bool("offline", false, "Block all network requests")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *output == "" || *plugin == "" {
		return 2
	}
	if !*allow || *offline || os.Getenv("GORGEOUS_OFFLINE") == "1" || api.IsOffline {
		return 5
	}
	previous, ok := os.LookupEnv("GORGEOUS_ALLOW_NETWORK")
	if err := os.Setenv("GORGEOUS_ALLOW_NETWORK", "1"); err != nil {
		return 5
	}
	defer func() {
		if ok {
			os.Setenv("GORGEOUS_ALLOW_NETWORK", previous)
		} else {
			os.Unsetenv("GORGEOUS_ALLOW_NETWORK")
		}
	}()

	err := updater.PrepareEditorUpdate(input, progress, *output, *plugin, *origin)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, updater.ErrEditorArguments):
		return 2
	case errors.Is(err, updater.ErrEditorMetadata):
		return 3
	case errors.Is(err, api.ErrInstallerUpgradeRequired):
		return 4
	default:
		return 1
	}
}

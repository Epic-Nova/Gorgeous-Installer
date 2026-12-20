package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"path/filepath"
	"strings"
)

// Go's flag parser stops at the first positional argument. Keep its value parsing,
// bool syntax and help handling, while allowing a project or archive anywhere.
func parseInstallerArguments(flags *flag.FlagSet, args []string) error {
	var options, positional []string
	var pendingProject, namedProject bool
	var checksumSet bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}

		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		option := flags.Lookup(name)
		if name == "expected-sha256" {
			if checksumSet {
				return fmt.Errorf("--expected-sha256 may be supplied only once")
			}
			checksumSet = true
		}
		if name == "project" {
			if namedProject {
				return fmt.Errorf("--project may be supplied only once")
			}
			namedProject = true
			if hasValue && value == "" {
				return fmt.Errorf("--project requires a project path")
			}
		}

		if option != nil && !hasValue {
			boolFlag, isBool := option.Value.(interface{ IsBoolFlag() bool })
			if !isBool || !boolFlag.IsBoolFlag() {
				if i+1 == len(args) || args[i+1] == "--" || isNamedOption(flags, args[i+1]) {
					// A standalone --project can refer to the positional project, e.g.
					// --project --cli Game.uproject or Game.uproject --cli --project.
					if name == "project" {
						pendingProject = true
						continue
					}
					return fmt.Errorf("--%s requires a value", name)
				}
				i++
				options = append(options, arg, args[i])
				continue
			}
		}
		options = append(options, arg)
	}

	if pendingProject {
		if len(positional) == 0 {
			return fmt.Errorf("--project requires a project path")
		}
		options = append(options, "--project="+positional[0])
		positional = positional[1:]
	}
	if len(positional) > 1 || (namedProject && len(positional) == 1 && !strings.EqualFold(filepath.Ext(positional[0]), ".zip")) {
		return fmt.Errorf("expected a single project or archive path, got an extra argument %q", positional[len(positional)-1])
	}
	options = append(options, "--")
	if err := flags.Parse(append(options, positional...)); err != nil {
		return err
	}
	if checksumSet {
		digest, err := hex.DecodeString(flags.Lookup("expected-sha256").Value.String())
		if err != nil || len(digest) != sha256.Size {
			return fmt.Errorf("--expected-sha256 requires exactly 64 hexadecimal characters")
		}
	}
	return nil
}

func isNamedOption(flags *flag.FlagSet, arg string) bool {
	if arg == "-" || !strings.HasPrefix(arg, "-") {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	return flags.Lookup(name) != nil || strings.HasPrefix(arg, "--") || name == "h"
}

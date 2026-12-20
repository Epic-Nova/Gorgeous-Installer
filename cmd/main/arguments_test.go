package main

import (
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestExpectedUpdateDigest(t *testing.T) {
	digest := strings.Repeat("aB", 32)
	for _, tt := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"--cli", "--expected-sha256", digest, "--install-zip", "payload.zip"}, true},
		{[]string{"--gui", "--install-zip", "payload.zip", "--expected-sha256=" + digest}, true},
		{[]string{"--expected-sha256="}, false},
		{[]string{"--expected-sha256", strings.Repeat("g", 64)}, false},
		{[]string{"--expected-sha256", digest[1:]}, false},
		{[]string{"--expected-sha256", digest, "--expected-sha256", digest}, false},
	} {
		flags := flag.NewFlagSet("installer", flag.ContinueOnError)
		flags.Bool("cli", false, "")
		flags.Bool("gui", false, "")
		flags.String("install-zip", "", "")
		expected := flags.String("expected-sha256", "", "")
		err := parseInstallerArguments(flags, tt.args)
		if (err == nil) != tt.valid || tt.valid && *expected != digest {
			t.Errorf("args %v: digest %q, err %v", tt.args, *expected, err)
		}
	}
}

func TestInstallerArgumentOrder(t *testing.T) {
	const project = "C:/Project With Spaces/Story.uproject"
	const archive = "C:/Downloads/Story Pack.zip"
	for _, test := range []struct {
		name      string
		args      []string
		project   string
		cli       bool
		rest      []string
		wantError bool
	}{
		{"cli first", []string{"--cli", "--project", project}, project, true, nil, false},
		{"project flag first", []string{"--project", project, "--cli"}, project, true, nil, false},
		{"cli between project and path", []string{"--project", "--cli", project}, project, true, nil, false},
		{"project positional first", []string{project, "--cli"}, "", true, []string{project}, false},
		{"project positional middle", []string{"--offline", project, "--cli"}, "", true, []string{project}, false},
		{"project positional last", []string{"--cli", "--offline", project}, "", true, []string{project}, false},
		{"attached value", []string{"--project=" + project, "--cli=true"}, project, true, nil, false},
		{"gui archive with project", []string{archive, "--gui", "--project", project}, project, false, []string{archive}, false},
		{"help-style separator", []string{"--cli", "--", "-relative.uproject"}, "", true, []string{"-relative.uproject"}, false},
		{"missing path after cli", []string{"--cli", "--project"}, "", false, nil, true},
		{"missing path before cli", []string{"--project", "--cli"}, "", false, nil, true},
		{"missing archive", []string{"--integration-pack", "--cli"}, "", false, nil, true},
		{"unknown trailing flag", []string{project, "--bogus"}, "", false, nil, true},
		{"extra project", []string{"--project", project, "Other.uproject"}, "", false, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fs := flag.NewFlagSet("installer", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			gotProject := fs.String("project", "", "")
			gotCLI := fs.Bool("cli", false, "")
			fs.Bool("gui", false, "")
			fs.Bool("offline", false, "")
			fs.String("integration-pack", "", "")
			err := parseInstallerArguments(fs, test.args)
			if test.wantError {
				if err == nil {
					t.Fatal("expected invalid arguments to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var rest []string
			rest = append(rest, fs.Args()...)
			if *gotProject != test.project || *gotCLI != test.cli || !reflect.DeepEqual(rest, test.rest) {
				t.Fatalf("got project %q, cli %t, positionals %v", *gotProject, *gotCLI, rest)
			}
		})
	}
}

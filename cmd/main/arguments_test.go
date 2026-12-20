package main

import (
	"flag"
	"io"
	"reflect"
	"testing"
)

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

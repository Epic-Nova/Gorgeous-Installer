package main

import "testing"

func TestWindowsProjectWindowDispatch(t *testing.T) {
	path := `C:\Games\Test Project\Ünicode.UPROJECT`
	for _, tc := range []struct {
		name, platform        string
		opts                  cliOptions
		gui, singleFile, want bool
	}{
		{"registered handler", "windows", cliOptions{ProjectPath: path}, true, false, true},
		{"Open with fallback", "windows", cliOptions{ProjectPath: path}, false, true, true},
		{"unrelated file", "windows", cliOptions{ProjectPath: path + ".zip"}, true, false, false},
		{"direct launch", "windows", cliOptions{ProjectPath: path}, false, false, false},
		{"CLI", "windows", cliOptions{ProjectPath: path, ExplicitCLIArg: true}, true, false, false},
		{"compatibility", "windows", cliOptions{ProjectPath: path, VerifyCompatibility: true}, true, false, false},
		{"update", "windows", cliOptions{ProjectPath: path, InstallZip: "update.zip"}, true, false, false},
		{"recompile", "windows", cliOptions{ProjectPath: path, RegenerateProject: true}, true, false, false},
		{"Linux", "linux", cliOptions{ProjectPath: path}, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := opensProjectWindow(tc.platform, tc.opts, tc.gui, tc.singleFile); got != tc.want {
				t.Fatalf("opensProjectWindow = %t, want %t", got, tc.want)
			}
		})
	}
}

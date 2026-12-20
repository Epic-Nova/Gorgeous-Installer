package publishing

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeDescriptorFixture(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadRuleFixture(t *testing.T, text string) PlatformRules {
	t.Helper()
	file := writeDescriptorFixture(t, filepath.Join(t.TempDir(), "Demo.uplugin"), text)
	r, err := ReadPlatformRules(file)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPlatformIdentifiers(t *testing.T) {
	for name, expected := range map[string]string{
		"WINDOWS": "Windows", "Win64": "Windows", "macOS": "Mac", "LinuxARM64": "LinuxArm64",
		"linux": "Linux", "iOS": "IOS", "tvOS": "TVOS", "visionOS": "VisionOS", "Android": "Android",
		"Console_2": "Console_2", "": "", "42": "", "-Next": "", "../Mac": "", "Mac+Win64": "",
		"Linux;exit": "", "Linux\n": "", "A B": "", "Mac%S%": "", "Win64&whoami": "", "X|Y": "",
	} {
		if got := CanonicalPlatform(name); got != expected {
			t.Errorf("%q => %q, want %q", name, got, expected)
		}
		u := expected
		if expected == "Windows" {
			u = "Win64"
		}
		if got := UnrealPlatform(name); got != u {
			t.Errorf("UAT %q => %q, want %q", name, got, u)
		}
	}
}

func TestPlatformAllowDeny(t *testing.T) {
	for _, test := range []struct {
		label, text, target string
		allowed             bool
	}{
		{"omitted support", `{}`, "Windows", true},
		{"empty support", `{"SupportedTargetPlatforms":[]}`, "Linux", true},
		{"explicit empty support", `{"SupportedTargetPlatforms":[],"HasExplicitPlatforms":true}`, "Linux", false},
		{"explicit omitted support", `{"HasExplicitPlatforms":true}`, "Android", false},
		{"root beats module", `{"SupportedTargetPlatforms":["Win64"],"Modules":[{"Name":"M","Type":"Runtime","PlatformAllowList":["Linux"]}]}`, "Linux", false},
		{"legacy root whitelist", `{"WhitelistPlatforms":["Mac"]}`, "Windows", false},
		{"root deny", `{"PlatformDenyList":["LinuxArm64"]}`, "LinuxArm64", false},
		{"modern wins", `{"Modules":[{"Name":"M","Type":"Runtime","WhitelistPlatforms":["Mac"],"PlatformAllowList":["Win64"],"BlacklistPlatforms":["Win64"],"PlatformDenyList":[]}]}`, "Windows", true},
		{"deny wins", `{"Modules":[{"Name":"M","Type":"Runtime","PlatformAllowList":["Win64"],"PlatformDenyList":["Win64"]}]}`, "Windows", false},
		{"empty module allow", `{"Modules":[{"Name":"M","Type":"Runtime","PlatformAllowList":[]}]}`, "Windows", false},
		{"explicit module", `{"Modules":[{"Name":"M","Type":"Runtime","HasExplicitPlatforms":true}]}`, "Linux", false},
		{"explicit named module", `{"Modules":[{"Name":"M","Type":"Runtime","HasExplicitPlatforms":true,"PlatformAllowList":["Linux"]}]}`, "Linux", true},
		{"runtime vs editor", `{"Modules":[{"Name":"Core","Type":"Runtime","BlacklistPlatforms":["Linux"]},{"Name":"Tools","Type":"Editor"}]}`, "Linux", false},
		{"runtime vs editor by target", `{"Modules":[{"Name":"Core","Type":"Runtime","WhitelistPlatforms":["Linux"]},{"Name":"Tools","Type":"Runtime","TargetAllowList":["Editor"]}]}`, "Windows", false},
		{"dependency is separate", `{"Plugins":[{"Name":"Tools","Enabled":true,"PlatformDenyList":["Win64"]}]}`, "Windows", true},
		{"no matching build config", `{"Modules":[{"Name":"M","Type":"Runtime","TargetConfigurationAllowList":["Test"]}]}`, "Linux", false},
		{"only shipping", `{"Modules":[{"Name":"M","Type":"Runtime","WhitelistTargetConfigurations":["Shipping"]}]}`, "Linux", true},
		{"editor desktop", `{"Modules":[{"Name":"M","Type":"Editor","WhitelistPlatforms":["Mac"]}]}`, "Mac", true},
		{"editor non-desktop", `{"Modules":[{"Name":"M","Type":"Editor"}]}`, "IOS", false},
		{"program only", `{"Modules":[{"Name":"M","Type":"Program"}]}`, "Windows", false},
		{"unsafe choice", `{}`, "Win64+Linux", false},
	} {
		t.Run(test.label, func(t *testing.T) {
			r := loadRuleFixture(t, test.text)
			if ok, why := r.Allows(test.target); ok != test.allowed || (why == "") != ok {
				t.Fatalf("Allows(%q)=(%v,%q), want %v", test.target, ok, why, test.allowed)
			}
		})
	}
}

func TestPlatformPartialSupportAndChoices(t *testing.T) {
	r := loadRuleFixture(t, `{
		"SupportedTargetPlatforms":["Win64","Linux","Android","Console_2"],
		"Modules":[
			{"Name":"Pipeline","Type":"Runtime","PlatformAllowList":["Android","Console_2"]},
			{"Name":"Core","Type":"Runtime","PlatformDenyList":["Android","console_2"]},
			{"Name":"Tools","Type":"Editor","PlatformAllowList":["Win64"]}]
	}`)
	expected := []string{"Windows", "Linux", "LinuxArm64", "Android", "Mac", "IOS", "TVOS", "VisionOS", "Console_2"}
	if got := r.Candidates(); !slices.Equal(got, expected) {
		t.Fatalf("candidates %v", got)
	}
	for target, excluded := range map[string]string{"Win64": "Pipeline", "linux": "Pipeline", "Android": "Core", "Console_2": "Core"} {
		if ok, why := r.Allows(target); !ok {
			t.Errorf("%s unexpectedly excluded: %s", target, why)
		}
		if got := r.ExcludedModules(target); !slices.Equal(got, []string{excluded}) {
			t.Errorf("%s exclusions %v", target, got)
		}
	}
	if ok, _ := r.Allows("Mac"); ok {
		t.Fatal("unlisted desktop target passed")
	}
}

func TestPlatformBinaryExpectations(t *testing.T) {
	for _, test := range []struct {
		text, platform string
		game, editor   bool
	}{
		{`{"CanContainContent":true}`, "Windows", false, false},
		{`{"Modules":[{"Name":"A","Type":"CookedOnly"}]}`, "Windows", true, false},
		{`{"Modules":[{"Name":"A","Type":"EditorNoCommandlet"}]}`, "Windows", false, true},
		{`{"Modules":[{"Name":"A","Type":"Runtime"}]}`, "Linux", true, true},
		{`{"Modules":[{"Name":"A","Type":"Runtime"}]}`, "IOS", true, false},
		{`{"Modules":[{"Name":"A","Type":"Runtime","TargetDenyList":["Editor"]}]}`, "Win64", true, false},
		{`{"Modules":[{"Name":"A","Type":"Runtime","PlatformDenyList":["Win64"]}]}`, "Windows", false, false},
	} {
		r := loadRuleFixture(t, test.text)
		p := test.platform
		if r.RequiresBinaries(p) != (test.game || test.editor) || r.RequiresGameBinaries(p) != test.game || r.RequiresEditorBinaries(p) != test.editor {
			t.Errorf("%s %s: game=%v editor=%v", test.text, p, r.RequiresGameBinaries(p), r.RequiresEditorBinaries(p))
		}
	}
}

func TestPlatformExtensionMerging(t *testing.T) {
	root := t.TempDir()
	path := writeDescriptorFixture(t, filepath.Join(root, "Plugins", "Runtime", "Sample", "My_Widget.uplugin"), `{
		"HasExplicitPlatforms":true, "SupportedTargetPlatforms":["Win64","Mac"],
		"Modules":[{"Name":"Main","Type":"Runtime","PlatformAllowList":["Win64","Mac"]}]
	}`)
	child := writeDescriptorFixture(t, filepath.Join(root, "Platforms", "VisionOS", "Plugins", "Runtime", "Sample", "My_Widget_VisionOS.uplugin"), `{
		"bIsPluginExtension":true, "SupportedTargetPlatforms":["VisionOS"],
		"Modules":[{"Name":"Main","Type":"Runtime","PlatformAllowList":["VisionOS"],"PlatformDenyList":["Mac"]}]
	}`)
	local := writeDescriptorFixture(t, filepath.Join(filepath.Dir(path), "Platforms", "Linux", "My_Widget_Linux.uplugin"), `{
		"bIsPluginExtension":true,"SupportedTargetPlatforms":["Linux"],
		"Modules":[{"Name":"Another","Type":"Runtime","PlatformAllowList":["Linux"]}]
	}`)
	writeDescriptorFixture(t, filepath.Join(filepath.Dir(child), "Other_VisionOS.uplugin"), "malformed unrelated file")
	writeDescriptorFixture(t, filepath.Join(filepath.Dir(child), "My_Widget_IOS.uplugin"), `{"SupportedTargetPlatforms":["IOS"]}`)
	r, err := ReadPlatformRules(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.ExtensionFiles(); !slices.Equal(got, []string{local, child}) {
		t.Fatalf("extensions %v", got)
	}
	for name, want := range map[string][]string{"VisionOS": {child}, "Linux": {local}, "LinuxArm64": nil, "Win64": nil} {
		if got := r.RequiredExtensions(name); !slices.Equal(got, want) {
			t.Errorf("%s requires %v, want %v", name, got, want)
		}
	}
	if ok, why := targetRules(r, "VisionOS"); ok || !strings.Contains(why, filepath.Base(child)) {
		t.Errorf("missing build guard for extension %s, got %v %q", child, ok, why)
	}
	if ok, why := targetRules(r, "Windows"); !ok {
		t.Errorf("an unrelated extension blocked the base plugin on Windows: %s", why)
	}
	for name, want := range map[string]bool{"Win64": true, "Mac": false, "VisionOS": true, "Linux": true, "IOS": false} {
		if ok, why := r.Allows(name); ok != want {
			t.Errorf("%s allowed=%v (%s)", name, ok, why)
		}
	}
	if _, err := ReadPlatformRules(child); err == nil || !strings.Contains(err.Error(), "parent") {
		t.Fatalf("opened child as primary: %v", err)
	}
}

func TestPlatformExtensionGroups(t *testing.T) {
	for _, tt := range []struct {
		suffix, fields string
		targets        []string
	}{
		{"Apple", "", []string{"Mac", "IOS", "TVOS", "VisionOS"}},
		{"Apple", `,"SupportedTargetPlatforms":["IOS","TVOS"]`, []string{"IOS", "TVOS"}},
		{"Apple", `,"Modules":[{"Name":"Support","Type":"Runtime","PlatformAllowList":["VisionOS"]}]`, []string{"VisionOS"}},
		{"Unix", "", []string{"Linux", "LinuxArm64"}},
		{"Microsoft", "", []string{"Windows"}},
		{"Win64", "", []string{"Windows"}},
		{"Desktop", "", []string{"Windows", "Linux", "LinuxArm64", "Mac"}},
	} {
		t.Run(tt.suffix, func(t *testing.T) {
			root := t.TempDir()
			path := writeDescriptorFixture(t, filepath.Join(root, "Plugins", "MyTool", "MyTool.uplugin"), `{}`)
			file := writeDescriptorFixture(t, filepath.Join(root, "Platforms", tt.suffix, "Plugins", "MyTool_"+tt.suffix+".uplugin"), `{"bIsPluginExtension":true`+tt.fields+`}`)
			r, err := ReadPlatformRules(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range r.Candidates() {
				var want []string
				if slices.Contains(tt.targets, p) {
					want = []string{file}
				}
				if got := r.RequiredExtensions(p); !slices.Equal(got, want) {
					t.Errorf("%s requires %v, want %v", p, got, want)
				}
			}
		})
	}
}

func TestPlatformInvalidDescriptor(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Unsafe.uplugin")
	if _, err := ReadPlatformRules(path); err == nil {
		t.Fatal("missing plugin was accepted")
	}
	for _, bad := range []string{"null", "{", `{"PlatformAllowList":"Win64"}`, `{"SupportedTargetPlatforms":["-Unattended"]}`, `{"Modules":[{"Name":"M","PlatformDenyList":["Win64+Linux"]}]}`} {
		writeDescriptorFixture(t, path, bad)
		if _, err := ReadPlatformRules(path); err == nil {
			t.Errorf("invalid input accepted: %s", bad)
		}
	}
	if _, err := ReadPlatformRules(writeDescriptorFixture(t, path, "\ufeff{}")); err != nil {
		t.Fatal(err)
	}
}

func TestUnrealDescriptorFormatting(t *testing.T) {
	raw := []byte("\ufeff" + `{ // a platform comment
		"DocsURL":"https://example.test/a/*x*/?a=,\"//",
		"Description":"text,} or ,] and two slashes \\",
		"SupportedTargetPlatforms":["Win64", /* comment on the final entry */ ],
		"Modules":[ { "Name":"Tools","Type":"Editor", }, ],
	}`)
	before := bytes.Clone(raw)
	var parsed struct{ DocsURL, Description string }
	if err := json.Unmarshal(normalizeDescriptorJSON(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, before) || parsed.DocsURL != `https://example.test/a/*x*/?a=,"//` || parsed.Description != `text,} or ,] and two slashes \` {
		t.Fatal("quoted text or original input changed")
	}
	r := loadRuleFixture(t, string(raw))
	if !r.RequiresEditorBinaries("Windows") || r.RequiresBinaries("Linux") {
		t.Fatal("lost descriptor restrictions")
	}
	for _, bad := range []string{`{"A":[,]}`, `{"A":1,,}`, `{,}`, `{} /*`, `{"A":"//}`, `{} /`, `{"A":t/**/rue}`} {
		if json.Valid(normalizeDescriptorJSON([]byte(bad))) {
			t.Errorf("accepted malformed JSON %q", bad)
		}
	}
}

func TestPlatformGameConfigurations(t *testing.T) {
	r := loadRuleFixture(t, `{"Modules":[
		{"Name":"Tools","Type":"DeveloperTool","PlatformAllowList":["Win64"]},
		{"Name":"Live","Type":"Runtime","PlatformAllowList":["Linux"],"TargetConfigurationDenyList":["Development"]},
		{"Name":"Standard","Type":"Runtime","PlatformAllowList":["Mac"]},
		{"Name":"Editor","Type":"Editor"}
	]}`)
	for _, tc := range []struct {
		platform      string
		dev, shipping bool
	}{{"Windows", true, false}, {"Linux", false, true}, {"Mac", true, true}, {"Android", false, false}} {
		if r.RequiresGameConfiguration(tc.platform, "Development") != tc.dev ||
			r.RequiresGameConfiguration(tc.platform, "Shipping") != tc.shipping ||
			r.RequiresGameConfiguration(tc.platform, "Test") {
			t.Errorf("unexpected build configurations for %s", tc.platform)
		}
	}
}

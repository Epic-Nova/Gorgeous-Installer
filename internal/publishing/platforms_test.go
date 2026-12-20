package publishing

import (
	"archive/zip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverPreservesProfileAndFilters(t *testing.T) {
	base := t.TempDir()
	profile := filepath.Join(base, "profile.json")
	c := Default()
	c.First, c.Last = "5.4", "5.5"
	c.Plugin = "test/Plugins/One/One.uplugin"
	c.Platforms = []string{"Win64", "Linux"}
	c.SDKPaths = map[string]string{"Linux": "sdk-all", "Linux@5.4": "sdk-54"}
	c.EngineRoot = "Engines"
	putFixture(t, filepath.Join(base, c.Plugin), `{"SupportedTargetPlatforms":["Win64","Linux","IOS"],"Modules":[{"Name":"Game","Type":"Runtime","PlatformDenyList":["Linux"]},{"Name":"Tools","Type":"Editor"}]}`)
	putFixture(t, filepath.Join(base, "test/Config/DefaultEngine.ini"), "[/Script/IOSRuntimeSettings.IOSRuntimeSettings]\nRemoteServerName=MacBuilder:2201\nRSyncUsername=build\n")
	opts, err := DiscoverPlatforms(profile, c)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]PlatformOption{}
	for _, o := range opts {
		found[o.Name] = o
	}
	if len(found["Windows"].Checks) != 2 || !found["Windows"].Allowed || found["Linux"].Allowed || found["Mac"].Allowed || !found["IOS"].Allowed {
		t.Fatalf("platforms %+v", found)
	}
	if v := found["IOS"].Checks[0]; v.Remote != "" || !strings.Contains(v.Detail, "build@MacBuilder:2201") {
		t.Fatalf("hint should never silently activate SSH: %+v", v)
	}
	if _, err = Plan(profile, c); err == nil || !strings.Contains(err.Error(), "Linux") {
		t.Fatalf("denied target: %v", err)
	}
	err = Run(context.Background(), profile, c, "test", nil)
	if err == nil {
		t.Fatal("executed denied selection")
	}
	if _, err := os.Stat(filepath.Join(base, "Exports")); !os.IsNotExist(err) {
		t.Fatal("preflight wrote output")
	}
	cfg, _, _, err := resolve(profile, c)
	if err != nil {
		t.Fatal(err)
	}
	if c.Platforms[0] != "Win64" || cfg.Platforms[0] != "Windows" || c.SDKPaths["Linux"] != "sdk-all" || platformValue(cfg.SDKPaths, "Linux", "5.4") != filepath.Join(base, "sdk-54") || platformValue(cfg.SDKPaths, "Linux", "5.5") != filepath.Join(base, "sdk-all") {
		t.Fatal("normalization or per-version override")
	}
	for _, bad := range [][]string{{"Win64", "Windows"}, {"Android+Mac"}, {"Mac -Build"}, {"../Mac"}} {
		c.Platforms = bad
		if _, _, _, err = resolve(profile, c); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestRemoteProfileNoNetworkAndExplicitDestinations(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH client not installed")
	}
	base := t.TempDir()
	c := Default()
	c.First, c.Last = "5.4", "5.5"
	c.Platforms = []string{"Mac"}
	c.Plugin = "Sample.uplugin"
	c.EngineRoot = ""
	c.RemoteTargets = map[string]string{"Mac": "test@mac.invalid", "Mac@5.5": "test@second.invalid:2201"}
	c.RemoteEngineRoots = map[string]string{"Mac": "/Volumes/Engines with Spaces"}
	putFixture(t, filepath.Join(base, c.Plugin), `{"Modules":[{"Name":"Sample","Type":"Runtime"}]}`)
	file := filepath.Join(base, "profile.json")
	lines, err := Plan(file, c)
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(lines, "\n")
	if !strings.Contains(plan, "test@mac.invalid") || !strings.Contains(plan, "second.invalid:2201") || !strings.Contains(plan, "/Volumes/Engines with Spaces") || !strings.Contains(plan, "sends plugin source") {
		t.Fatal(plan)
	}
	c.RemoteTargets["Mac"] = "bad;host"
	if _, err = Plan(file, c); err == nil {
		t.Fatal("accepted invalid host")
	}
	c.SkipPlugin = true
	c.Plugin = "Missing.uplugin"
	c.Items = []Item{{Name: "Project", Path: "Sample.uproject", Kind: "demo"}}
	if _, err = Plan(file, c); err == nil || !strings.Contains(err.Error(), "platform-specific") {
		t.Fatal("unexpected Win64 fallback")
	}
	c.Items[0].Path = "sample.ps1"
	putFixture(t, filepath.Join(base, c.Items[0].Path), "throw 'script must not run'")
	if _, err = Plan(file, c); err != nil {
		t.Fatal(err)
	}
}

func TestSSHAddressAndTargetArguments(t *testing.T) {
	for _, s := range []string{"-oProxyCommand=test", "a b", "a\n", "host:0", "a:99999", "local;go", "user@a@b", "user:password@machine", "host && x", "host:22:23", ".."} {
		if _, err := remoteArgs(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	args, err := remoteArgs("ue@builder:2222")
	if err != nil || !contains(args, "StrictHostKeyChecking=yes") || !contains(args, "2222") || args[len(args)-2] != "ue@builder" || strings.Contains(args[len(args)-1], "ue@builder") {
		t.Fatal(args[:2], err)
	}
	uatArgs := localPluginArgs("test.uplugin", "out", []string{"Windows", "Linux", "Android"}, "Win64")
	if !contains(uatArgs, "-TargetPlatforms=Win64+Linux+Android") || contains(uatArgs, "-NoHostPlatform") {
		t.Fatal(uatArgs)
	}
	if !contains(localPluginArgs("X", "Y", []string{"Android"}, "Win64"), "-NoHostPlatform") {
		t.Fatal("host binaries leaked")
	}
}

func TestRemotePackageIsolation(t *testing.T) {
	root := t.TempDir()
	pack := func(name string) string {
		archive := filepath.Join(root, "worker.zip")
		f, err := os.Create(archive)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for _, n := range []string{"One.uplugin", "Binaries/Mac/UnrealEditor.modules", "Binaries/Win64/vendor.dll", name} {
			w, e := z.Create(n)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = w.Write([]byte("{}")); e != nil {
				t.Fatal(e)
			}
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		return archive
	}
	for _, n := range []string{"../leak", "/outside", "Binaries/../leak", "C:/leak", "a\\b", "One.uplugin"} {
		if err := unpackReply(context.Background(), pack(n), filepath.Join(t.TempDir(), "part")); err == nil {
			t.Fatal(n)
		}
	}
	dst := filepath.Join(root, "remote")
	if err := unpackReply(context.Background(), pack("Intermediate/Build/Mac/UnrealGame/Shipping/One.precompiled"), dst); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(root, "result")
	putFixture(t, filepath.Join(result, "One.uplugin"), `{"Modules":[{"Name":"One","Type":"Runtime"}]}`)
	rules, err := ReadPlatformRules(filepath.Join(result, "One.uplugin"))
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyTarget(result, "One.uplugin", "Mac", rules, true); err == nil {
		t.Fatal("UAT filtered requested platform")
	}
	if err = mergeTarget(dst, result, "Mac"); err != nil {
		t.Fatal(err)
	}
	if err = verifyTarget(result, "One.uplugin", "Mac", rules, true); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(result, "Binaries/Win64/vendor.dll")) {
		t.Fatal("unrelated artifacts merged")
	}
}

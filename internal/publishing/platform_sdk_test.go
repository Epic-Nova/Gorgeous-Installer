package publishing

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Set GORGEOUS_TEST_ENGINE_ROOT to exercise installed engines without
// launching Unreal, a remote process or an SDK resolver.
func TestSDKLocalInstallations(t *testing.T) {
	root := os.Getenv("GORGEOUS_TEST_ENGINE_ROOT")
	if root == "" {
		t.Skip("requires local Unreal installations")
	}
	engines, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	c := Config{EngineRoot: root}
	start := time.Now()
	n := 0
	for _, engine := range engines {
		version, ok := strings.CutPrefix(engine.Name(), "UE_")
		if !ok || !engine.IsDir() || !exists(uat(engineDir(c, version))) {
			continue
		}
		for _, p := range enginePlatforms(c, version) {
			check, _ := inspectSDK(c, version, p)
			if check.Detail == "" || check.Version != version {
				t.Errorf("%s %s: missing preflight metadata", version, p)
			}
			t.Logf("%s %-12s ready=%t %s", version, p, check.Ready, check.Detail)
			n++
		}
	}
	if n == 0 {
		t.Fatal("no engine targets found")
	}
	t.Logf("%d checks in %s", n, time.Since(start))
}

func sdkFixture(t *testing.T) (Config, string) {
	t.Helper()
	c := Config{EngineRoot: t.TempDir(), SDKPaths: map[string]string{}}
	base := engineDir(c, "5.4")
	putFixture(t, uat(base), "fixture")
	for _, name := range []string{"UE_SDKS_ROOT", "LINUX_MULTIARCH_ROOT", "ANDROID_HOME", "ANDROID_SDK_ROOT", "JAVA_HOME", "NDKROOT", "NDK_ROOT", "ANDROID_NDK_ROOT", "ProgramFiles"} {
		t.Setenv(name, "")
	}
	return c, filepath.Join(base, "Engine")
}

func TestSDKEngineTargetsAndOptionalComponents(t *testing.T) {
	c, e := sdkFixture(t)
	putFixture(t, filepath.Join(e, "Build", "InstalledBuild.txt"), "")
	putFixture(t, filepath.Join(e, "Config", "BaseEngine.ini"), "[InstalledPlatforms]\nHasInstalledPlatformInfo=true\n"+
		"+InstalledPlatformConfigurations=(PlatformName=\"Win64\",Configuration=\"Shipping\",PlatformType=\"Game\",Architecture=\"arm64\",RequiredFile=\"Engine\\Binaries\\Win64\\missing.target\")\n"+
		"+InstalledPlatformConfigurations=(PlatformName=\"Win64\",Configuration=\"Shipping\",PlatformType=\"Game\",Architecture=\"x64\",RequiredFile=\"Engine\\Binaries\\Win64\\x64.target\")\n"+
		"+InstalledPlatformConfigurations=(PlatformName=\"Wasm\",Configuration=\"Shipping\",PlatformType=\"Game\",RequiredFile=\"Engine/Binaries/Wasm/my.target\")\n"+
		"+InstalledPlatformConfigurations=(PlatformName=\"Other\",PlatformType=\"Editor\")\n")
	putFixture(t, filepath.Join(e, "Config", "VulkanPC", "DataDrivenPlatformInfo.ini"), "[DataDrivenPlatformInfo]\nbIsFakePlatform=true")
	putFixture(t, filepath.Join(e, "Config", "Windows", "DataDrivenPlatformInfo.ini"), "[DataDrivenPlatformInfo]\nUBTPlatformName=Win64")
	putFixture(t, filepath.Join(e, "Platforms", "Custom", "Config", "DataDrivenPlatformInfo.ini"), "[DataDrivenPlatformInfo]\nUBTPlatformName=MyKit")
	if got := enginePlatforms(c, "5.4"); !slices.Equal(got, []string{"MyKit", "Wasm", "Windows"}) {
		t.Fatalf("platforms = %v", got)
	}
	if check, _ := inspectHostSDK(c, "5.4", "Wasm", "Win64"); check.Ready || !strings.Contains(check.Detail, "my.target") {
		t.Fatalf("uninstalled target: %+v", check)
	}
	if check, _ := inspectHostSDK(c, "5.4", "Linux", "Win64"); check.Ready || !strings.Contains(check.Detail, "not listed") {
		t.Fatalf("unknown installed target: %+v", check)
	}
	putFixture(t, filepath.Join(e, "Binaries", "Win64", "x64.target"), "x64")
	if check, _ := inspectHostSDK(c, "5.4", "Windows", "Win64"); !check.Ready {
		t.Fatalf("one missing arch: %+v", check)
	}
	putFixture(t, filepath.Join(e, "Binaries", "Wasm", "my.target"), "Wasm")
	auto := t.TempDir()
	c.SDKPaths["Wasm"] = auto
	putFixture(t, filepath.Join(auto, "HostWin64", "Wasm", "OutputEnvVars.txt"), "")
	if check, env := inspectHostSDK(c, "5.4", "Wasm", "Win64"); !check.Ready || !slices.Contains(env, "UE_SDKS_ROOT="+auto) {
		t.Fatalf("custom SDK: %+v %v", check, env)
	}
}

func TestSDKLinuxVersionAndResolver(t *testing.T) {
	c, e := sdkFixture(t)
	putFixture(t, filepath.Join(e, "Build", "InstalledBuild.txt"), "")
	putFixture(t, filepath.Join(e, "Config", "Linux", "Linux_SDK.json"), "{\n// offline metadata\n\"MainVersion\":\"v22_test\",\n}")
	c.SDKScript = filepath.Join(e, "resolve.ps1")
	putFixture(t, c.SDKScript, "throw 'Preflight must never execute this file'")
	if check, _ := inspectHostSDK(c, "5.4", "Linux", "Win64"); check.Ready || !strings.Contains(check.Detail, "UnrealGame-Linux-Shipping.target") {
		t.Fatalf("missing Launcher target: %+v", check)
	}
	for _, p := range []string{"Linux", "LinuxArm64"} {
		putFixture(t, filepath.Join(e, "Binaries", p, "UnrealGame-"+p+"-Shipping.target"), "target")
		if check, env := inspectHostSDK(c, "5.4", p, "Win64"); !check.Ready || !strings.Contains(check.Detail, "v22_test") || !strings.Contains(check.Detail, "resolver") || len(env) != 0 {
			t.Fatalf("resolver: %+v %v", check, env)
		}
	}
	sdk := t.TempDir()
	c.SDKPaths["Linux"] = filepath.Join(sdk, "wrong")
	c.SDKPaths["Linux@5.4"] = sdk
	c.SDKPaths["LinuxArm64"] = sdk
	putFixture(t, filepath.Join(sdk, "ToolchainVersion.txt"), "v21_test")
	for _, tool := range []string{"clang++", "llvm-ar", "ld.lld"} {
		putFixture(t, filepath.Join(sdk, "x86_64-unknown-linux-gnu", "bin", tool+".exe"), "tool")
	}
	if check, _ := inspectHostSDK(c, "5.4", "Linux", "Win64"); check.Ready {
		t.Fatal("wrong version silently accepted")
	}
	putFixture(t, filepath.Join(sdk, "ToolchainVersion.txt"), "v22_test\r\n")
	if check, env := inspectHostSDK(c, "5.4", "Linux", "Win64"); !check.Ready || !slices.Contains(env, "LINUX_MULTIARCH_ROOT="+sdk+string(filepath.Separator)) {
		t.Fatalf("override: %+v %v", check, env)
	}
	if check, _ := inspectHostSDK(c, "5.4", "LinuxArm64", "Win64"); check.Ready {
		t.Fatal("x64 tools cannot satisfy Arm64")
	}
	if os.Getenv("LINUX_MULTIARCH_ROOT") != "" {
		t.Fatal("preflight changed parent environment")
	}
}

func TestSDKAndroidChecksNDKAndJDK(t *testing.T) {
	c, e := sdkFixture(t)
	putFixture(t, filepath.Join(e, "Config", "Android", "Android_SDK.json"), "{\"MainVersion\":\"r25b\",\"MinVersion\":\"r25b\",\"MaxVersion\":\"r26c\",\"ndk\":\"25.1.1\",}")
	root := t.TempDir()
	c.SDKPaths["Android"] = root
	putFixture(t, filepath.Join(root, "platforms", "android-33", "android.jar"), "api")
	putFixture(t, filepath.Join(root, "jdk", "bin", "java.exe"), "jdk")
	putFixture(t, filepath.Join(root, "jdk", "release"), "JAVA_VERSION=\"11.0.2\"")
	ndk := filepath.Join(root, "ndk", "25.1.1")
	putFixture(t, filepath.Join(ndk, "toolchains", "llvm", "file"), "llvm")
	putFixture(t, filepath.Join(ndk, "source.properties"), "Pkg.Revision = 27.1.1")
	if check, _ := inspectHostSDK(c, "5.4", "Android", "Win64"); check.Ready || !strings.Contains(check.Detail, "NDK") {
		t.Fatalf("NDK %v", check)
	}
	putFixture(t, filepath.Join(ndk, "source.properties"), "Pkg.Revision = 25.1.1")
	if check, _ := inspectHostSDK(c, "5.4", "Android", "Win64"); check.Ready || !strings.Contains(check.Detail, "JAVA_HOME") {
		t.Fatalf("JDK %v", check)
	}
	putFixture(t, filepath.Join(root, "jdk", "release"), "JAVA_VERSION=\"17.0.6\"")
	if check, env := inspectHostSDK(c, "5.4", "Android", "Win64"); !check.Ready || !slices.Contains(env, "NDKROOT="+ndk) || !slices.Contains(env, "JAVA_HOME="+filepath.Join(root, "jdk")) {
		t.Fatalf("Android %+v %v", check, env)
	}
}

func TestSDKAppleHostAndWindowsKit(t *testing.T) {
	c, e := sdkFixture(t)
	for _, p := range []string{"Mac", "IOS", "TVOS", "VisionOS"} {
		if check, _ := inspectHostSDK(c, "5.4", p, "Win64"); check.Ready || !strings.Contains(check.Detail, "remote Mac") {
			t.Fatalf("Apple host: %+v", check)
		}
	}
	dev := t.TempDir()
	c.SDKPaths["IOS"] = dev
	putFixture(t, filepath.Join(dev, "usr", "bin", "xcodebuild"), "xcode")
	putFixture(t, filepath.Join(dev, "Platforms", "iPhoneOS.platform", "Developer", "SDKs", "iPhoneOS.sdk", "Info.plist"), "sdk")
	if check, env := inspectHostSDK(c, "5.4", "IOS", "Mac"); !check.Ready || !slices.Contains(env, "DEVELOPER_DIR="+dev) {
		t.Fatalf("iOS SDK %+v %v", check, env)
	}
	kit := t.TempDir()
	c.SDKPaths["Windows"] = kit
	putFixture(t, filepath.Join(e, "Config", "Windows", "Windows_SDK.json"), "{\"MinVersion\":\"10.0.10000.0\",\"MaxVersion\":\"10.9.99999.0\"}")
	for _, v := range []string{"10.0.9000.0", "10.0.26100.0"} {
		putFixture(t, filepath.Join(kit, "Include", v, "um", "Windows.h"), "header")
		putFixture(t, filepath.Join(kit, "Lib", v, "um", "x64", "kernel32.lib"), "lib")
		check, _ := inspectHostSDK(c, "5.4", "Windows", "Win64")
		if check.Ready != (v == "10.0.26100.0") {
			t.Fatalf("Windows kit %s %+v", v, check)
		}
	}
}

package publishing

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Discovery is read-only. In particular it must never run Turnkey, SDK setup
// scripts, or commands supplied by the profile before the publisher approves.
type engineTarget struct {
	name, config, receipt string
}

func installedTargets(engine string) []engineTarget {
	data, _ := os.ReadFile(filepath.Join(engine, "Engine", "Config", "BaseEngine.ini"))
	_, section, ok := strings.Cut(string(data), "[InstalledPlatforms]")
	if !ok {
		return nil
	}
	var targets []engineTarget
	for line := range strings.SplitSeq(section, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break
		}
		key, value, _ := strings.Cut(line, "=")
		if strings.TrimSpace(strings.TrimPrefix(key, "+")) != "InstalledPlatformConfigurations" {
			continue
		}
		fields := map[string]string{}
		for pair := range strings.SplitSeq(strings.Trim(value, " ()"), ",") {
			k, v, _ := strings.Cut(pair, "=")
			fields[strings.TrimSpace(k)] = strings.Trim(v, " \"")
		}
		name := CanonicalPlatform(fields["PlatformName"])
		if name == "" || fields["ProjectType"] == "Content" || (fields["PlatformType"] != "" && fields["PlatformType"] != "Game") {
			continue
		}
		targets = append(targets, engineTarget{name, fields["Configuration"], strings.ReplaceAll(fields["RequiredFile"], "\\", "/")})
	}
	return targets
}

// Launcher manifests also list optional components that are not installed.
// Source builds and platform extensions can instead register a data-driven target.
func enginePlatforms(c Config, version string) []string {
	engine := engineDir(c, version)
	var names []string
	add := func(name string) {
		if p := CanonicalPlatform(name); p != "" && !slices.Contains(names, p) {
			names = append(names, p)
		}
	}
	for _, t := range installedTargets(engine) {
		add(t.name)
	}
	for _, folder := range []string{"Config", "Platforms"} {
		base := filepath.Join(engine, "Engine", folder)
		dirs, _ := os.ReadDir(base)
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			dir := filepath.Join(base, d.Name())
			if folder == "Platforms" {
				dir = filepath.Join(dir, "Config")
			}
			data, err := os.ReadFile(filepath.Join(dir, "DataDrivenPlatformInfo.ini"))
			if err != nil {
				continue
			}
			name := d.Name()
			for line := range strings.SplitSeq(string(data), "\n") {
				key, val, _ := strings.Cut(strings.TrimSpace(line), "=")
				switch strings.TrimSpace(key) {
				case "UBTPlatformName":
					if v := strings.Trim(val, " \""); v != "" {
						name = v
					}
				case "bIsFakePlatform", "bIsDisabled":
					if strings.EqualFold(strings.TrimSpace(val), "true") {
						name = ""
					}
				}
				if name == "" {
					break
				}
			}
			add(name)
		}
	}
	slices.Sort(names)
	return names
}

// At least one architecture must be present for each advertised game build.
// For example, an absent Win64 arm64 receipt must not invalidate an x64 build.
func missingTarget(engine, platform string) string {
	if !exists(filepath.Join(engine, "Engine", "Build", "InstalledBuild.txt")) {
		return ""
	}
	targets := installedTargets(engine)
	if len(targets) == 0 {
		// Older launchers do not always provide a complete manifest.
		if platform == "Linux" || platform == "LinuxArm64" {
			file := "UnrealGame-" + platform + "-Shipping.target"
			if !exists(filepath.Join(engine, "Engine", "Binaries", platform, file)) {
				return file + " missing. Enable " + platform + " in Launcher options."
			}
		}
		return ""
	}
	found := false
	missing := map[string]string{}
	for _, t := range targets {
		if !strings.EqualFold(t.name, platform) {
			continue
		}
		found = true
		if t.config != "Development" && t.config != "Shipping" {
			continue
		}
		if t.receipt == "" || (filepath.IsLocal(t.receipt) && exists(filepath.Join(engine, t.receipt))) {
			missing[t.config] = ""
		} else if _, seen := missing[t.config]; !seen {
			missing[t.config] = filepath.Base(t.receipt)
		}
	}
	if !found {
		return platform + " not listed by this installed engine. Choose another engine or remote host."
	}
	for _, cfg := range []string{"Shipping", "Development"} {
		if file := missing[cfg]; file != "" {
			return file + " missing. Enable " + platform + " in Launcher options."
		}
	}
	return ""
}

// UE 5.4 SDK descriptors contain comments and trailing commas. Only read
// simple string keys, never use arbitrary descriptor values as absolute paths.
var sdkField = regexp.MustCompile("(?m)(?:^|[{,])\\s*\"([a-zA-Z0-9_-]+)\"\\s*:\\s*\"([a-zA-Z0-9_.-]+)\"")

func sdkMetadata(engine, platform string) map[string]string {
	if platform == "LinuxArm64" {
		platform = "Linux"
	}
	if isAppleTarget(platform) {
		platform = "Apple"
	}
	spec := map[string]string{}
	for _, dir := range []string{filepath.Join(engine, "Engine", "Config", platform), filepath.Join(engine, "Engine", "Platforms", platform, "Config")} {
		data, err := os.ReadFile(filepath.Join(dir, platform+"_SDK.json"))
		if err != nil {
			continue
		}
		for _, m := range sdkField.FindAllSubmatch(data, -1) {
			if value := string(m[2]); value != "." && value != ".." {
				spec[string(m[1])] = value
			}
		}
	}
	return spec
}

func isAppleTarget(p string) bool { return p == "Mac" || p == "IOS" || p == "TVOS" || p == "VisionOS" }
func sdkDir(p string) bool {
	if p == "" {
		return false
	}
	d, e := os.Stat(p)
	return e == nil && d.IsDir()
}
func sdkHost() string {
	switch runtime.GOOS {
	case "windows":
		return "Win64"
	case "darwin":
		return "Mac"
	default:
		return "Linux"
	}
}

func inspectSDK(c Config, version, platform string) (PlatformCheck, []string) {
	return inspectHostSDK(c, version, CanonicalPlatform(platform), sdkHost())
}

func inspectHostSDK(c Config, version, platform, host string) (PlatformCheck, []string) {
	engine := engineDir(c, version)
	deny := func(reason string) (PlatformCheck, []string) {
		return PlatformCheck{Version: version, Detail: reason}, nil
	}
	if platform == "" {
		return deny("Invalid target platform")
	}
	switch {
	case platform == "Windows" && host != "Win64":
		return deny("Win64 requires a Windows build machine")
	case isAppleTarget(platform) && host != "Mac":
		return deny("Choose a remote Mac with Xcode")
	case (platform == "Linux" || platform == "LinuxArm64") && host == "Mac":
		return deny("Choose a remote Linux host")
	}
	if reason := missingTarget(engine, platform); reason != "" {
		return deny(reason)
	}
	root := platformValue(c.SDKPaths, platform, version)
	if root != "" && !sdkDir(root) {
		return deny("SDK directory missing: " + root)
	}
	spec := sdkMetadata(engine, platform)
	auto := os.Getenv("UE_SDKS_ROOT")
	hostRoot := ""
	if auto != "" {
		hostRoot = filepath.Join(auto, "Host"+host)
	}
	var detail string
	var env []string
	var problem string
	switch {
	case platform == "Windows":
		detail, env, problem = windowsKit(root, hostRoot, spec)
	case platform == "Linux" || platform == "LinuxArm64":
		detail, env, problem = linuxTools(c, engine, host, platform, root, hostRoot, spec)
	case isAppleTarget(platform):
		detail, env, problem = xcodeSDK(platform, root, spec)
	case platform == "Android":
		detail, env, problem = androidSDK(root, hostRoot, spec)
	default:
		if root != "" {
			hostRoot = filepath.Join(root, "Host"+host)
			env = []string{"UE_SDKS_ROOT=" + root}
		}
		name := spec["AutoSDKPlatform"]
		if name == "" {
			name = UnrealPlatform(platform)
		}
		if hostRoot == "" || !sdkDir(filepath.Join(hostRoot, name)) {
			return deny("Set UE_SDKS_ROOT containing Host" + host + "/" + name + " or choose a remote host")
		}
		detail = "AutoSDK " + name + " found. UAT checks the toolchain at build time."
	}
	if problem != "" {
		return deny(problem)
	}
	return PlatformCheck{Version: version, Ready: true, Detail: detail}, env
}

func linuxTools(c Config, engine, host, platform, root, hostRoot string, spec map[string]string) (string, []string, string) {
	version := spec["MainVersion"]
	var dirs []string
	if root != "" {
		dirs = []string{root, filepath.Join(root, version)}
	} else {
		dirs = append(dirs, os.Getenv("LINUX_MULTIARCH_ROOT"))
		if version != "" {
			if hostRoot != "" {
				dirs = append(dirs, filepath.Join(hostRoot, "Linux_x64", version))
			}
			dirs = append(dirs, filepath.Join(engine, "Engine", "Extras", "ThirdPartyNotUE", "SDKs", "Host"+host, "Linux_x64", version))
			if c.Scratch != "" {
				dirs = append(dirs, filepath.Join(c.Scratch, "LinuxSDK", version))
			}
			if host == "Win64" {
				dirs = append(dirs, filepath.Join("C:/UnrealToolchains", version), filepath.Join("D:/UnrealToolchains", version))
			}
		}
	}
	arch, ext := "x86_64-unknown-linux-gnu", ""
	if platform == "LinuxArm64" {
		arch = "aarch64-unknown-linux-gnueabi"
	}
	if host == "Win64" {
		ext = ".exe"
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		marker, _ := os.ReadFile(filepath.Join(dir, "ToolchainVersion.txt"))
		line, _, _ := strings.Cut(string(marker), "\n")
		if version != "" && strings.TrimSpace(line) != version {
			continue
		}
		bin := filepath.Join(dir, arch, "bin")
		if exists(filepath.Join(bin, "clang++"+ext)) && exists(filepath.Join(bin, "llvm-ar"+ext)) && exists(filepath.Join(bin, "ld.lld"+ext)) {
			return "Linux SDK " + version + " at " + dir, []string{"LINUX_MULTIARCH_ROOT=" + filepath.Clean(dir) + string(filepath.Separator)}, ""
		}
	}
	if root == "" && c.SDKScript != "" && host == "Win64" {
		if !exists(c.SDKScript) {
			return "", nil, "Linux SDK resolver missing: " + c.SDKScript
		}
		return "Linux SDK " + version + " deferred to resolver at build time", nil, ""
	}
	return "", nil, strings.TrimSpace("Set LINUX_MULTIARCH_ROOT or an SDK path for " + arch + " " + version)
}

// Compare dotted numeric SDK versions without lexical ordering (e.g. 10 vs 9).
func sdkNumbers(v string) []int {
	var out []int
	for part := range strings.SplitSeq(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	for len(out) > 1 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out
}

func windowsKit(root, hostRoot string, spec map[string]string) (string, []string, string) {
	dirs := []string{root}
	var env []string
	if root == "" {
		dirs = append(dirs, os.Getenv("WindowsSdkDir"))
		if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
			dirs = append(dirs, filepath.Join(pf, "Windows Kits", "10"))
		}
		if hostRoot != "" {
			dirs = append(dirs, filepath.Join(hostRoot, "Win64", "Windows Kits", "10"))
		}
	} else {
		env = []string{"WindowsSdkDir=" + filepath.Clean(root) + string(filepath.Separator)}
	}
	min, max := sdkNumbers(spec["MinVersion"]), sdkNumbers(spec["MaxVersion"])
	best := ""
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		versions, _ := os.ReadDir(filepath.Join(dir, "Include"))
		for _, v := range versions {
			n := sdkNumbers(v.Name())
			if len(n) == 0 || slices.Compare(n, min) < 0 || len(max) > 0 && slices.Compare(n, max) > 0 || slices.Compare(n, sdkNumbers(best)) <= 0 {
				continue
			}
			if exists(filepath.Join(dir, "Include", v.Name(), "um", "Windows.h")) && exists(filepath.Join(dir, "Lib", v.Name(), "um", "x64", "kernel32.lib")) {
				best = v.Name()
			}
		}
	}
	if best != "" {
		return "Windows SDK " + best + " detected. UBT selects MSVC.", env, ""
	}
	if root != "" {
		return "", nil, "No compatible Windows SDK headers and libraries in " + root
	}
	// UBT can also find installations registered outside the default locations.
	return "Windows SDK registry and MSVC checks deferred to UBT", nil, ""
}

func xcodeSDK(platform, root string, spec map[string]string) (string, []string, string) {
	if root == "" {
		root = os.Getenv("DEVELOPER_DIR")
	}
	if root == "" {
		root = "/Applications/Xcode.app/Contents/Developer"
	}
	if strings.HasSuffix(root, ".app") {
		root = filepath.Join(root, "Contents", "Developer")
	}
	name := map[string]string{"Mac": "MacOSX", "IOS": "iPhoneOS", "TVOS": "AppleTVOS", "VisionOS": "XROS"}[platform]
	folder := filepath.Join(root, "Platforms", name+".platform", "Developer", "SDKs")
	files, _ := os.ReadDir(folder)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), name) && strings.HasSuffix(f.Name(), ".sdk") && sdkDir(filepath.Join(folder, f.Name())) && exists(filepath.Join(root, "usr", "bin", "xcodebuild")) {
			return "Xcode " + name + " SDK found. UBT checks Xcode " + spec["MainVersion"], []string{"DEVELOPER_DIR=" + root}, ""
		}
	}
	return "", nil, "Set DEVELOPER_DIR to Xcode with the " + name + " SDK"
}

func ndkVersion(path string) string {
	data, _ := os.ReadFile(filepath.Join(path, "source.properties"))
	for line := range strings.SplitSeq(string(data), "\n") {
		key, v, _ := strings.Cut(line, "=")
		if strings.TrimSpace(key) != "Pkg.Revision" {
			continue
		}
		n := sdkNumbers(strings.TrimSpace(v))
		if len(n) < 1 {
			continue
		}
		r := "r" + strconv.Itoa(n[0])
		if len(n) > 1 && n[1] > 0 && n[1] < 26 {
			r += string(rune('a' + n[1]))
		}
		return r
	}
	return ""
}

func androidSDK(root, hostRoot string, spec map[string]string) (string, []string, string) {
	explicit := root != ""
	if !explicit {
		auto := spec["AutoSDKDirectory"]
		if auto == "" {
			auto = spec["MainVersion"]
		}
		if hostRoot != "" && auto != "" {
			for _, file := range []string{"Setup.bat", "Setup.sh", "setup.bat", "setup.sh"} {
				if exists(filepath.Join(hostRoot, "Android", auto, file)) {
					return "Android AutoSDK " + auto + " found. UAT checks setup at build time.", nil, ""
				}
			}
		}
		for _, key := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
			if v := os.Getenv(key); v != "" {
				root = v
				break
			}
		}
		if root == "" && os.Getenv("LOCALAPPDATA") != "" {
			root = filepath.Join(os.Getenv("LOCALAPPDATA"), "Android", "Sdk")
		}
	}
	if !sdkDir(root) || !sdkDir(filepath.Join(root, "platforms")) {
		return "", nil, "Set ANDROID_HOME to an Android SDK with platform packages"
	}
	var ndks []string
	if !explicit {
		ndks = append(ndks, os.Getenv("NDKROOT"), os.Getenv("NDK_ROOT"), os.Getenv("ANDROID_NDK_ROOT"))
	}
	if spec["ndk"] != "" {
		ndks = append(ndks, filepath.Join(root, "ndk", spec["ndk"]))
	}
	installed, _ := os.ReadDir(filepath.Join(root, "ndk"))
	for _, d := range installed {
		ndks = append(ndks, filepath.Join(root, "ndk", d.Name()))
	}
	ndks = append(ndks, filepath.Join(root, "ndk-bundle"))
	ndk, revision := "", ""
	for _, path := range ndks {
		if path == "" || !sdkDir(filepath.Join(path, "toolchains", "llvm")) {
			continue
		}
		v := ndkVersion(path)
		if v == "" || v < spec["MinVersion"] || spec["MaxVersion"] != "" && v > spec["MaxVersion"] {
			continue
		}
		ndk, revision = path, v
		break
	}
	if ndk == "" {
		return "", nil, strings.TrimSpace("Install compatible Android NDK " + spec["MainVersion"] + " with LLVM")
	}
	jdk := []string{os.Getenv("JAVA_HOME"), filepath.Join(root, "jbr"), filepath.Join(root, "jdk")}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		jdk = append(jdk, filepath.Join(pf, "Android", "Android Studio", "jbr"))
	}
	for _, j := range jdk {
		if j == "" || (!exists(filepath.Join(j, "bin", "java.exe")) && !exists(filepath.Join(j, "bin", "java"))) {
			continue
		}
		data, _ := os.ReadFile(filepath.Join(j, "release"))
		var java int
		for line := range strings.SplitSeq(string(data), "\n") {
			if _, err := fmt.Sscanf(line, "JAVA_VERSION=\"%d", &java); err == nil {
				break
			}
		}
		if java == 0 || java < 17 && spec["ndk"] != "" {
			continue
		}
		return fmt.Sprintf("Android SDK, NDK %s, Java %d", revision, java), []string{"ANDROID_HOME=" + root, "ANDROID_SDK_ROOT=" + root, "NDKROOT=" + ndk, "NDK_ROOT=" + ndk, "JAVA_HOME=" + j}, ""
	}
	return "", nil, "Set JAVA_HOME to a compatible JDK"
}

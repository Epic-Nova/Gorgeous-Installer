"""One-shot Unreal BuildPlugin worker sent over a verified SSH connection."""
import json
import os
import pathlib
import shutil
import stat
import subprocess
import sys
import tempfile
import zipfile


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def verify_engine(job):
    system = sys.platform
    target = job["platform"]
    require(system.startswith("linux") or system == "darwin", "Expected a Linux or macOS build host")
    apple_sdks = {"Mac": "macosx", "IOS": "iphoneos", "TVOS": "appletvos", "VisionOS": "xros"}
    if target in apple_sdks:
        require(system == "darwin", "An Apple target requires a Mac")
        subprocess.run(["xcrun", "--sdk", apple_sdks[target], "--show-sdk-path"],
                       check=True, stdout=sys.stderr)
    if target in ("Linux", "LinuxArm64"):
        require(system.startswith("linux"), "A remote Linux build requires a Linux host")
    parent = job["root"] or ("/Users/Shared/Epic Games" if system == "darwin" else str(pathlib.Path.home() / "UnrealEngine"))
    engine = pathlib.Path(parent) / ("UE_" + job["version"]) / "Engine"
    metadata = json.loads((engine / "Build/Build.version").read_text(encoding="utf-8-sig"))
    require(str(metadata["MajorVersion"]) + "." + str(metadata["MinorVersion"]) == job["version"],
            "Installed engine does not match the requested version")
    runner = engine / "Build/BatchFiles/RunUAT.sh"
    require(runner.is_file(), "Remote RunUAT.sh is missing")
    return runner


def main():
    job = json.loads(sys.stdin.buffer.readline().decode("utf-8"))
    runner = verify_engine(job)
    target = job["platform"]
    with tempfile.TemporaryDirectory(prefix="gorgeous-plugin-") as work:
        root = pathlib.Path(work)
        source = root / "source.zip"
        with source.open("wb") as stream:
            shutil.copyfileobj(sys.stdin.buffer, stream)
        with zipfile.ZipFile(source) as archive:
            for info in archive.infolist():
                path = pathlib.PurePosixPath(info.filename)
                require(not path.is_absolute() and ".." not in path.parts and path.parts[0] == job["plugin"],
                        "Invalid plugin member")
                dest = pathlib.Path(archive.extract(info, root))
                if (info.external_attr >> 16) & stat.S_IXUSR:
                    dest.chmod(0o700)
        plugin = root / job["plugin"] / (job["plugin"] + ".uplugin")
        output = root / "package"
        args = ["bash", str(runner), "BuildPlugin", "-Plugin=" + str(plugin),
                "-Package=" + str(output), "-TargetPlatforms=" + target,
                "-Rocket", "-Unattended", "-NoP4"]
        if target not in ("Mac", "Linux"):
            args.append("-NoHostPlatform")
        subprocess.run(args, cwd=root, stdout=sys.stderr, check=True)
        require((output / plugin.name).is_file(), "Remote build produced no descriptor")
        with zipfile.ZipFile(sys.stdout.buffer, "w", compression=zipfile.ZIP_DEFLATED) as result:
            for file in sorted(output.rglob("*")):
                if not file.is_file():
                    continue
                require(output in file.resolve().parents, "Link outside the remote package")
                result.write(file, file.relative_to(output).as_posix())


if __name__ == "__main__":
    main()

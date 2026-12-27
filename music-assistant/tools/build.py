"""Build standalone Music Assistant plugin archives without writing into the source tree."""

import argparse
import gzip
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

TOOLS = Path(__file__).resolve().parent
PLUGINS = TOOLS.parent / "plugins"
DOWNLOADS = TOOLS.parents[1] / "downloads"


def plugin_dirs():
    return {p.name: p for p in sorted(PLUGINS.iterdir())
            if p.is_dir() and re.fullmatch(r"[a-z][a-z0-9-]*", p.name)}


def package(plugin, binary, output):
    # Explicit inputs keep credentials, development helpers and caches out of the mount.
    files = {name: TOOLS / name for name in ("mount.sh", "preflight.py")}
    for name in ("checks.py", "README.md", "provider/__init__.py", "provider/plugin.py",
                 "provider/manifest.json", "provider/icon_monochrome.svg"):
        files[name] = plugin / name
    files[f"provider/{plugin.name}"] = binary
    if plugin.name == "network-guard":
        # The Go dashboard embeds the same shield in both themes.
        files["provider/icon.svg"] = files["provider/icon_dark.svg"] = plugin / "worker/web/favicon.svg"
        files["LICENSE.x-net"] = plugin / "LICENSE.x-net"
    else:
        for name in ("provider/icon.svg", "provider/icon_dark.svg"):
            files[name] = plugin / name
    with output.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as stream:
        with tarfile.open(fileobj=stream, mode="w|") as archive:
            for name, source in sorted(files.items()):
                if source.is_symlink() or not source.is_file():
                    raise ValueError(f"Expected a regular file: {source}")
                entry = tarfile.TarInfo(name)
                entry.mode = 0o755 if source == binary or name == "mount.sh" else 0o644
                entry.size = source.stat().st_size
                with source.open("rb") as contents:
                    archive.addfile(entry, contents)


def build(plugin, go, arch, output):
    env = dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="0", GOWORK="off",
               GOPATH=str(DOWNLOADS / "go-manager"), GOCACHE=str(DOWNLOADS / "go-manager-cache"))
    output.mkdir(parents=True, exist_ok=True)
    destination = output / f"{plugin.name}-linux-{arch}.tar.gz"
    with tempfile.TemporaryDirectory(dir=output) as tmp:
        binary = Path(tmp) / plugin.name
        subprocess.run([go, "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                        "-ldflags=-s -w", "-o", binary, "."],
                       cwd=plugin / "worker", env=env, check=True)
        archive = Path(tmp) / destination.name
        package(plugin, binary, archive)
        archive.replace(destination)
    return destination


def main():
    plugins = plugin_dirs()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("plugin", nargs="?", choices=sorted(plugins), help="default: build all")
    parser.add_argument("--arch", choices=("arm64", "amd64"), default="arm64")
    parser.add_argument("--output", type=Path, default=DOWNLOADS / "music-assistant")
    parser.add_argument("--go", help="Go compiler path")
    args = parser.parse_args()
    bundled = DOWNLOADS / "go-admin/go/bin" / ("go.exe" if os.name == "nt" else "go")
    go = shutil.which(args.go) if args.go else (bundled if bundled.is_file() else shutil.which("go"))
    if not go:
        parser.error("Go compiler not found. Use --go PATH.")
    for plugin in [plugins[args.plugin]] if args.plugin else plugins.values():
        print(build(plugin, Path(go).resolve(), args.arch, args.output.resolve()))


if __name__ == "__main__":
    main()

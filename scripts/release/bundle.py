#!/usr/bin/env python3
"""Prepare private preview bundles and versioned release manifests; never publish."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import tarfile
import tempfile
import zipfile
import urllib.parse
import urllib.request

MAX_ASSET = 512 * 1024 * 1024
VERSION = re.compile(r"v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?(\+[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?\Z")
DIGEST = re.compile(r"[a-f0-9]{64}\Z")


def canonical_version(value):
    if not VERSION.fullmatch(value):
        raise ValueError("release must be a semantic version")
    prerelease = value.split("+", 1)[0].partition("-")[2]
    if any(part.isdigit() and len(part) > 1 and part[0] == "0" for part in prerelease.split(".")):
        raise ValueError("numeric prerelease components cannot have leading zeroes")
    return "v" + value.removeprefix("v")


def checksum(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as source:
        for chunk in iter(lambda: source.read(256 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def public_url(value):
    parsed = urllib.parse.urlparse(value)
    if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password or parsed.fragment or parsed.query:
        raise ValueError("static anonymous HTTPS asset URL required")
    return value


class HTTPSRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, request, fp, code, message, headers, new_url):
        parsed = urllib.parse.urlparse(new_url)
        if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password:
            raise ValueError("unsafe dependency redirect")
        return super().redirect_request(request, fp, code, message, headers, new_url)


def download(asset, cache):
    public_url(asset["url"])
    if not DIGEST.fullmatch(asset["sha256"]):
        raise ValueError("dependency SHA256 required")
    cache = Path(cache)
    cache.mkdir(parents=True, exist_ok=True)
    target = cache / asset["sha256"]
    if target.is_file() and not target.is_symlink() and checksum(target) == asset["sha256"]:
        return target
    opener = urllib.request.build_opener(HTTPSRedirect())
    temporary = None
    try:
        with opener.open(asset["url"], timeout=120) as response, tempfile.NamedTemporaryFile(dir=cache, delete=False) as output:
            temporary = Path(output.name)
            size = 0
            while chunk := response.read(256 * 1024):
                size += len(chunk)
                if size > MAX_ASSET:
                    raise ValueError("dependency exceeds size limit")
                output.write(chunk)
        if not temporary.stat().st_size or checksum(temporary) != asset["sha256"]:
            raise ValueError("dependency checksum mismatch")
        temporary.replace(target)
        return target
    finally:
        if temporary is not None:
            temporary.unlink(missing_ok=True)


def binary_artifact(dist, name):
    artifacts = json.loads((dist / "artifacts.json").read_text())
    candidates = [x for x in artifacts if x.get("type") == "Binary" and x.get("goos") == "linux" and x.get("goarch") == "amd64" and (x.get("name") == name or x.get("extra", {}).get("ID") == name)]
    if len(candidates) != 1:
        raise ValueError(f"expected one Linux amd64 {name} artifact")
    source = Path(candidates[0]["path"]).resolve()
    if not source.is_relative_to(dist.resolve()) or not source.is_file() or source.is_symlink():
        raise ValueError("invalid GoReleaser binary path")
    return source


def extract_litestream(archive, target):
    with tarfile.open(archive, "r:gz") as stream:
        members = [member for member in stream.getmembers() if member.name.removeprefix("./") == "litestream"]
        if len(members) != 1 or not members[0].isfile() or not 0 < members[0].size <= 128 * 1024 * 1024:
            raise ValueError("invalid Litestream binary archive")
        with stream.extractfile(members[0]) as source, target.open("wb") as output:
            shutil.copyfileobj(source, output)
    target.chmod(0o755)


def package_frontend(build, output, version):
    build, output = Path(build), Path(output)
    if not (build / "index.html").is_file() or not (build / "pc-config.js").is_file():
        raise ValueError("build the static UI before preparing release assets")
    archive = output / ("pocketcargo-ui-" + version + ".zip")
    with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as target:
        for file in sorted(build.rglob("*")):
            if file.is_symlink():
                raise ValueError("UI artifact must not contain symlinks")
            if file.is_file():
                target.write(file, file.relative_to(build))
        target.write("LICENSE", "LICENSE")
        target.write("THIRD_PARTY_NOTICES.md", "THIRD_PARTY_NOTICES.md")
        target.write("docs/frontend-deployment.md", "README.md")
    return archive


def prepare(args):
    dist = Path(args.dist)
    metadata = json.loads((dist / "metadata.json").read_text())
    version = canonical_version(metadata["version"])
    repository = args.repository or os.environ.get("GITHUB_REPOSITORY", "PocketCargo/pocketcargo")
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise ValueError("invalid source repository")
    dependencies = json.loads(Path(args.dependencies).read_text())
    output, tools, control, preview = (dist / part for part in ["release", "tools-context", "control-context", "preview"])
    for directory in [output, tools, control, preview]:
        directory.mkdir(parents=True, exist_ok=True)
    binary = binary_artifact(dist, "pocketcargo")
    agent = binary_artifact(dist, "pocketcargo-agent")
    for target in [output / "pocketcargo-linux-amd64", control / "pocketcargo", preview / "pocketcargo-linux-amd64"]:
        shutil.copyfile(binary, target)
        target.chmod(0o755)
    shutil.copyfile(agent, tools / "pocketcargo-agent")
    (tools / "pocketcargo-agent").chmod(0o755)
    agent_asset = output / "pocketcargo-agent-linux-amd64"
    shutil.copyfile(agent, agent_asset)
    agent_asset.chmod(0o755)
    shutil.copyfile("LICENSE", control / "LICENSE")
    shutil.copyfile("THIRD_PARTY_NOTICES.md", control / "THIRD_PARTY_NOTICES.md")
    shutil.copyfile("THIRD_PARTY_NOTICES.md", output / "THIRD_PARTY_NOTICES.md")
    shutil.copyfile("THIRD_PARTY_NOTICES.md", preview / "THIRD_PARTY_NOTICES.md")
    (control / "workspace/pb_data").mkdir(parents=True, exist_ok=True)
    (control / "workspace/pb_data/.keep").touch()
    ui = package_frontend("frontend/build", output, version)
    shutil.copyfile(ui, preview / ui.name)
    licenses = tools / "licenses"
    licenses.mkdir(exist_ok=True)
    shutil.copyfile("LICENSE", licenses / "pocketcargo.LICENSE")
    shutil.copyfile("THIRD_PARTY_NOTICES.md", licenses / "THIRD_PARTY_NOTICES.md")
    ls = download(dependencies["litestream"], args.cache)
    extract_litestream(ls, tools / "litestream")
    shutil.copyfile(download(dependencies["litestream_license"], args.cache), licenses / "litestream.LICENSE")
    (licenses / "NOTICE").write_text("PocketCargo: MIT; corresponding source: https://github.com/" + repository + "\nLitestream: Apache-2.0; source: https://github.com/benbjohnson/litestream/tree/v" + dependencies["litestream_version"] + "\nAlpine packages retain their individual licenses; full third-party notices and the installed package manifest are in THIRD_PARTY_NOTICES.md and alpine-packages.txt. Source/package recipes: https://gitlab.alpinelinux.org/alpine/aports\n")
    for role in ["docker", "rootless"]:
        shutil.copyfile(download(dependencies[role], args.cache), preview / (role + ".tgz"))
    for archive in dist.glob("*.tar.gz"):
        shutil.copyfile(archive, output / archive.name)
    image_tag = version.replace("+", "_")
    result = {"version": version, "repository": repository, "tools_tag": "ghcr.io/" + repository.lower() + "-tools:" + image_tag, "control_tag": "ghcr.io/" + repository.lower() + ":" + image_tag}
    (dist / "release-metadata.json").write_text(json.dumps(result, indent=2) + "\n")
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a") as output_file:
            for key, value in result.items():
                output_file.write(key + "=" + value + "\n")
    print("Prepared verified Linux amd64 release contexts for " + version)


def finalize(args):
    dist = Path(args.dist)
    metadata = json.loads((dist / "release-metadata.json").read_text())
    dependencies = json.loads(Path(args.dependencies).read_text())
    output = dist / ("preview" if args.tools_archive else "release")
    output.mkdir(exist_ok=True)
    version = canonical_version(metadata["version"])
    base = args.download_base or "https://github.com/" + metadata["repository"] + "/releases/download/" + urllib.parse.quote(version, safe="")
    public_url(base)
    manifest = {"schema": 1, "release": version, "os": "linux", "architecture": "amd64", "binary": {"url": base + "/pocketcargo-linux-amd64", "sha256": checksum(output / "pocketcargo-linux-amd64")}, "docker": dependencies["docker"], "rootless": dependencies["rootless"], "tools_image": args.tools_image}
    if args.tools_archive:
        archive = Path(args.tools_archive)
        target = output / "pocketcargo-tools.tar"
        if archive.resolve() != target.resolve():
            shutil.copyfile(archive, target)
        manifest["tools_archive"] = {"url": base + "/pocketcargo-tools.tar", "sha256": checksum(target)}
        for role in ["docker", "rootless"]:
            manifest[role] = {"url": base + "/" + role + ".tgz", "sha256": checksum(output / (role + ".tgz"))}
        local = {"version": 1, "architecture": "amd64", "owner": "pcops", "binary": {"path": "pocketcargo-linux-amd64", "sha256": manifest["binary"]["sha256"]}, "docker": {"path": "docker.tgz", "sha256": manifest["docker"]["sha256"]}, "rootless": {"path": "rootless.tgz", "sha256": manifest["rootless"]["sha256"]}, "tools_image": args.tools_image, "tools_archive": {"path": "pocketcargo-tools.tar", "sha256": manifest["tools_archive"]["sha256"]}}
        (output / "bootstrap-manifest.json").write_text(json.dumps(local, indent=2) + "\n")
    elif not re.fullmatch(r"ghcr\.io/[a-z0-9_./-]+@sha256:[a-f0-9]{64}", args.tools_image):
        raise ValueError("published tools reference must be an immutable GHCR repository digest")
    (output / "pocketcargo-install-linux-amd64.json").write_text(json.dumps(manifest, indent=2) + "\n")
    install_template = Path("scripts/install.sh").read_text()
    if "__POCKETCARGO_INSTALL_VERSION__" not in install_template:
        raise ValueError("install.sh template is missing its version placeholder")
    install_script = output / "install.sh"
    install_script.write_text(install_template.replace("__POCKETCARGO_INSTALL_VERSION__", version))
    install_script.chmod(0o755)
    files = sorted(path for path in output.iterdir() if path.is_file() and path.name != "checksums.txt")
    (output / "checksums.txt").write_text("".join(checksum(path) + "  " + path.name + "\n" for path in files))
    print("Wrote installation manifest and complete checksums for " + version)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["prepare", "finalize"])
    parser.add_argument("--dist", default="dist")
    parser.add_argument("--dependencies", default="build/release-dependencies.json")
    parser.add_argument("--cache", default=".release-cache")
    parser.add_argument("--repository")
    parser.add_argument("--tools-image")
    parser.add_argument("--tools-archive")
    parser.add_argument("--download-base")
    args = parser.parse_args()
    if args.command == "prepare":
        prepare(args)
    else:
        if not args.tools_image:
            parser.error("--tools-image is required for finalize")
        finalize(args)


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""Generate or verify THIRD_PARTY_NOTICES.md from locked dependencies.

The generated notice file covers the Linux amd64 release artifacts:
* the Go standard library and Go modules linked into pocketcargo/pocketcargo-agent;
* frontend npm packages from frontend/package-lock.json;
* Litestream and the Alpine packages used by the tools image;
* base-image and application-image notes that are not represented by code in this repository.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
FRONTEND = ROOT / "frontend"
STATIC_LICENSES = Path(__file__).resolve().parent / "static-licenses"
DEFAULT_OUTPUT = ROOT / "THIRD_PARTY_NOTICES.md"

LICENSE_PREFIXES = ("LICENSE", "LICENCE", "COPYING", "NOTICE", "UNLICENSE")
SPDX_STATIC = {
    "0BSD": "0BSD.txt",
    "Apache-2.0": "Apache-2.0.txt",
    "BSD-3-Clause": "BSD-3-Clause.txt",
    "ISC": "ISC.txt",
    "MIT": "MIT.txt",
    "MPL-2.0": "MPL-2.0.txt",
    "OFL-1.1": "OFL-1.1.txt",
}

ALPINE_PACKAGES = [
    ("alpine-baselayout", "GPL-2.0-only"),
    ("alpine-baselayout-data", "GPL-2.0-only"),
    ("alpine-keys", "MIT"),
    ("alpine-release", "MIT"),
    ("apk-tools", "GPL-2.0-only"),
    ("busybox", "GPL-2.0-only"),
    ("busybox-binsh", "GPL-2.0-only"),
    ("ca-certificates", "MPL-2.0 AND MIT"),
    ("ca-certificates-bundle", "MPL-2.0 AND MIT"),
    ("coreutils", "GPL-3.0-or-later"),
    ("findutils", "GPL-3.0-or-later"),
    ("gzip", "GPL-3.0-or-later"),
    ("libapk2", "GPL-2.0-only"),
    ("libcrypto3", "Apache-2.0"),
    ("libssl3", "Apache-2.0"),
    ("musl", "MIT"),
    ("musl-utils", "MIT AND BSD-2-Clause AND GPL-2.0-or-later"),
    ("scanelf", "GPL-2.0-only"),
    ("sqlite", "SQLite blessing (public domain)"),
    ("ssl_client", "GPL-2.0-only"),
    ("tar", "GPL-3.0-or-later"),
    ("zlib", "Zlib"),
]

ALPINE_LICENSE_TEXTS = [
    ("GPL-2.0", "GPL-2.0.txt", "GPL-2.0-only and GPL-2.0-or-later packages"),
    ("GPL-3.0", "GPL-3.0.txt", "GPL-3.0-or-later packages"),
    ("LGPL-2.1", "LGPL-2.1.txt", "LGPL-2.1-or-later packages"),
    ("MPL-2.0", "MPL-2.0.txt", "MPL-2.0 packages"),
    ("Apache-2.0", "Apache-2.0.txt", "Apache-2.0 packages"),
    ("MIT", "MIT.txt", "MIT packages"),
    ("BSD-2-Clause", "BSD-2-Clause.txt", "BSD-2-Clause packages"),
    ("ISC", "ISC.txt", "ISC packages"),
    ("Zlib", "Zlib.txt", "zlib package"),
    ("bzip2-1.0.6", "bzip2-1.0.6.txt", "bzip2-1.0.6 packages"),
    ("SQLite blessing", "SQLite-blessing.txt", "sqlite package"),
]


def normalize_text(text: str) -> str:
    return text.replace("\r\n", "\n").replace("\r", "\n").strip() + "\n"


def text_hash(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def fenced(text: str) -> str:
    runs = re.findall(r"`+", text)
    length = max([len(run) for run in runs] + [2]) + 1
    fence = "`" * max(3, length)
    return fence + "\n" + text.rstrip() + "\n" + fence


def classify_license(text: str) -> str:
    lowered = text.lower()
    if "bzip2" in lowered and "redistribution and use" in lowered:
        return "bzip2-1.0.6"
    if "apache license" in lowered and "version 2.0" in lowered:
        return "Apache-2.0"
    if "mozilla public license version 2.0" in lowered:
        return "MPL-2.0"
    if "gnu lesser general public license" in lowered and "version 2.1" in lowered:
        return "LGPL-2.1"
    if "gnu affero general public license" in lowered and "version 3" in lowered:
        return "AGPL-3.0"
    if "gnu general public license" in lowered:
        if "version 3" in lowered:
            return "GPL-3.0"
        if "version 2" in lowered:
            return "GPL-2.0"
    if "sil open font license" in lowered and "version 1.1" in lowered:
        return "OFL-1.1"
    if "redistribution and use in source and binary forms" in lowered:
        if "neither the name" in lowered or "endorse or promote" in lowered:
            return "BSD-3-Clause"
        return "BSD-2-Clause"
    if "permission to use, copy, modify, and/or distribute this software for any purpose" in lowered:
        if "provided that the above copyright notice" in lowered:
            return "ISC"
        return "0BSD"
    if "mit license" in lowered or "permission is hereby granted, free of charge" in lowered:
        return "MIT"
    if "this software is provided 'as-is'" in lowered or ("zlib" in lowered and "altered source versions" in lowered):
        return "Zlib"
    if "author disclaims copyright" in lowered or "public domain" in lowered:
        return "SQLite blessing"
    if "isc license" in lowered:
        return "ISC"
    return "See license text"


def read_license_files(directory: Path) -> list[tuple[str, str]]:
    if not directory.is_dir():
        return []
    found: list[tuple[str, str]] = []
    for path in sorted(directory.iterdir()):
        if path.is_file() and path.name.upper().startswith(LICENSE_PREFIXES):
            text = normalize_text(path.read_text(encoding="utf-8", errors="replace"))
            if text.strip():
                found.append((path.name, text))
    return found


def add_license_text(texts: dict[str, dict[str, object]], text: str, label: str) -> None:
    key = text_hash(text)
    entry = texts.setdefault(key, {"text": text, "users": []})
    users = entry["users"]
    assert isinstance(users, list)
    if label not in users:
        users.append(label)


def normalize_npm_license(value: object) -> str:
    if isinstance(value, str):
        return value.strip()
    if isinstance(value, dict):
        return normalize_npm_license(value.get("type", ""))
    if isinstance(value, list):
        return " OR ".join(part for part in (normalize_npm_license(item) for item in value) if part)
    return ""


def static_license_text(spdx: str) -> str | None:
    filename = SPDX_STATIC.get(spdx)
    if not filename:
        return None
    path = STATIC_LICENSES / filename
    if not path.is_file():
        return None
    return normalize_text(path.read_text(encoding="utf-8"))


def parse_json_stream(output: str) -> list[dict[str, object]]:
    decoder = json.JSONDecoder()
    items: list[dict[str, object]] = []
    offset = 0
    while offset < len(output):
        while offset < len(output) and output[offset].isspace():
            offset += 1
        if offset >= len(output):
            break
        item, offset = decoder.raw_decode(output, offset)
        items.append(item)
    return items


def collect_go() -> tuple[list[dict[str, object]], dict[str, dict[str, object]], str]:
    env = dict(os.environ)
    env.update({"GOOS": "linux", "GOARCH": "amd64"})
    main_module = subprocess.check_output(
        ["go", "list", "-m", "-f", "{{.Path}}"], cwd=ROOT, text=True
    ).strip()
    template = "{{if not .Standard}}{{if .Module}}{{.Module.Path}}|{{.Module.Version}}{{end}}{{end}}"
    output = subprocess.check_output(
        ["go", "list", "-deps", "-f", template, "./cmd/pocketcargo", "./cmd/pocketcargo-agent"],
        cwd=ROOT,
        env=env,
        text=True,
    )
    requested: set[tuple[str, str]] = set()
    for line in output.splitlines():
        line = line.strip()
        if not line:
            continue
        path, _, version = line.partition("|")
        path, version = path.strip(), version.strip()
        if not path or not version or path == main_module:
            continue
        requested.add((path, version))

    module_info: dict[str, dict[str, object]] = {}
    raw_modules = subprocess.check_output(["go", "list", "-m", "-json", "all"], cwd=ROOT, text=True)
    for item in parse_json_stream(raw_modules):
        path = str(item.get("Path", ""))
        if path:
            module_info[path] = item

    records: list[dict[str, object]] = []
    texts: dict[str, dict[str, object]] = {}
    for path, requested_version in sorted(requested):
        info = module_info.get(path)
        if not info:
            raise RuntimeError(f"module metadata not found for {path}@{requested_version}")
        if info.get("Replace"):
            replacement = info["Replace"]
            assert isinstance(replacement, dict)
            if replacement.get("Dir"):
                info = replacement
        directory = Path(str(info.get("Dir", "")))
        version = str(info.get("Version") or requested_version)
        files = read_license_files(directory)
        if not files:
            raise RuntimeError(f"no license files found for Go module {path}@{version} in {directory}")
        primary_id = classify_license(files[0][1])
        if primary_id == "See license text" and len(files) > 1:
            primary_id = classify_license(files[1][1])
        license_label = primary_id
        if any(name.upper().startswith("NOTICE") for name, _ in files) or len(files) > 1:
            license_label += " (+ notices)"
        records.append({
            "name": path,
            "version": version,
            "license": license_label,
            "files": ", ".join(name for name, _ in files),
        })
        for name, text in files:
            add_license_text(texts, text, f"{path}@{version} ({name})")

    go_license = normalize_text(
        (STATIC_LICENSES / "Go-LICENSE.txt").read_text(encoding="utf-8")
    )
    return records, texts, go_license


def collect_npm() -> tuple[list[dict[str, object]], dict[str, dict[str, object]]]:
    lock_path = FRONTEND / "package-lock.json"
    lock = json.loads(lock_path.read_text(encoding="utf-8"))
    packages: dict[str, object] = lock.get("packages", {})
    rows: list[dict[str, object]] = []
    texts: dict[str, dict[str, object]] = {}
    for key, raw_meta in packages.items():
        if not key.startswith("node_modules/") or not isinstance(raw_meta, dict):
            continue
        meta = raw_meta
        package_dir = FRONTEND / key
        name = key.rsplit("node_modules/", 1)[-1]
        package_json = package_dir / "package.json"
        if package_json.is_file():
            try:
                pj = json.loads(package_json.read_text(encoding="utf-8"))
                name = str(pj.get("name") or name)
            except (OSError, ValueError):
                pass
        version = str(meta.get("version") or "")
        license_id = normalize_npm_license(meta.get("license"))
        if not license_id and package_json.is_file():
            try:
                pj = json.loads(package_json.read_text(encoding="utf-8"))
                license_id = normalize_npm_license(pj.get("license"))
            except (OSError, ValueError):
                pass
        platform_specific = any(key in meta for key in ("os", "cpu", "libc"))
        files = [] if platform_specific else read_license_files(package_dir)
        if not license_id and files:
            license_id = classify_license(files[0][1])
        if not license_id:
            raise RuntimeError(f"no license metadata or license file for npm package {name}@{version}")
        if files:
            for filename, text in files:
                add_license_text(texts, text, f"{name}@{version} ({filename})")
        else:
            fallback = static_license_text(license_id)
            if fallback is None:
                raise RuntimeError(f"no license text fallback for {name}@{version}: {license_id}")
            add_license_text(texts, fallback, f"{name}@{version} (SPDX: {license_id})")
        rows.append({"name": name, "version": version, "license": license_id})
    rows.sort(key=lambda row: (str(row["name"]).lower(), str(row["version"]), str(row["license"])))
    return rows, texts


def render_license_texts(texts: dict[str, dict[str, object]]) -> list[str]:
    lines: list[str] = []
    entries = sorted(
        texts.values(),
        key=lambda entry: (str(sorted(entry["users"])[0]).lower(), str(sorted(entry["users"])[0])),
    )
    for index, entry in enumerate(entries, 1):
        users = sorted(entry["users"])
        lines.append(f"#### 3.{index} License text")
        lines.append("")
        lines.append("Used by:")
        lines.append("")
        for user in users:
            lines.append(f"- `{user}`")
        lines.append("")
        lines.append(fenced(str(entry["text"])))
        lines.append("")
    return lines


def generate() -> str:
    go_records, go_texts, go_license = collect_go()
    npm_rows, npm_texts = collect_npm()

    lines: list[str] = []
    lines.extend([
        "# Third-Party Notices",
        "",
        "PocketCargo is licensed under the MIT License (see [LICENSE](./LICENSE)).",
        "This file lists third-party components included in the PocketCargo Linux",
        "amd64 release artifacts and reproduces their license and notice texts.",
        "It is generated by `python3 scripts/release/generate_notices.py`; do not",
        "edit it by hand.",
        "",
        "## Scope",
        "",
        "- `pocketcargo` and `pocketcargo-agent` executables (Go standard library and modules)",
        "- static UI archive (`frontend` npm dependency tree)",
        "- `pocketcargo-tools` image (Alpine packages, Litestream and the agent binary)",
        "- `pocketcargo` control-plane image (binary, static UI assets and Distroless base image)",
        "",
        "## Go standard library and runtime",
        "",
        "The Linux amd64 binaries include the Go runtime and standard library, which",
        "are distributed under the following license (the Go language version is",
        "declared in `go.mod`):",
        "",
        fenced(go_license),
        "",
        "Go also publishes the following additional patent grant:",
        "",
        fenced(normalize_text((STATIC_LICENSES / "Go-PATENTS.txt").read_text(encoding="utf-8"))),
        "",
        "## Go modules",
        "",
        f"The Linux amd64 `pocketcargo` and `pocketcargo-agent` binaries link {len(go_records)}",
        "third-party Go modules. `(+ notices)` indicates that the module also ships a",
        "separate NOTICE or additional license file, reproduced below.",
        "",
        "| Module | Version | License | License files |",
        "| --- | --- | --- | --- |",
    ])
    for record in go_records:
        lines.append(
            f"| `{record['name']}` | `{record['version']}` | {record['license']} | {record['files']} |"
        )
    lines.extend(["", "### Go license and notice texts", ""])
    lines.extend(render_license_texts(go_texts))
    lines.extend([
        "## Frontend npm dependencies",
        "",
        f"`frontend/package-lock.json` locks {len(npm_rows)} packages. Packages whose npm",
        "tarball does not ship a standalone license file are covered by the SPDX license",
        "text reproduced below from the package metadata. Platform-specific optional",
        "packages are listed for completeness; a release build installs only the",
        "matching build platform's packages. UI components under",
        "`frontend/src/lib/components/ui/` are derived from shadcn-svelte (MIT)",
        "templates.",
        "",
        "| Package | Version | License |",
        "| --- | --- | --- |",
    ])
    for row in npm_rows:
        lines.append(f"| `{row['name']}` | `{row['version']}` | {row['license']} |")
    mpl_packages = [row for row in npm_rows if str(row["license"]).startswith("MPL-2.0")]
    if mpl_packages:
        lines.extend([
            "",
            "MPL-2.0 source availability: source for the MPL-2.0 packages is available",
            "from the upstream npm packages and their source repositories:",
            "",
        ])
        for row in mpl_packages:
            lines.append(
                f"- `{row['name']}@{row['version']}` — https://www.npmjs.com/package/{row['name']}/v/{row['version']}"
            )
    lines.extend(["", "### npm license texts", ""])
    lines.extend(render_license_texts(npm_texts))

    lines.extend([
        "## Tools image components",
        "",
        "### Litestream",
        "",
        "The `pocketcargo-tools` image includes Litestream 0.5.8 (Apache-2.0),",
        "downloaded from https://github.com/benbjohnson/litestream. The build also",
        "installs the upstream license at",
        "`/usr/share/licenses/pocketcargo-tools/litestream.LICENSE`.",
        "",
        fenced(normalize_text((STATIC_LICENSES / "litestream.LICENSE").read_text(encoding="utf-8"))),
        "",
        "### Alpine Linux packages",
        "",
        "The `pocketcargo-tools` image is based on Alpine Linux 3.22 and installs",
        "`ca-certificates`, `sqlite`, `coreutils`, `findutils`, `tar` and `gzip`.",
        "The following Alpine packages are present; the exact installed versions,",
        "licenses and source origins are recorded at image build time in",
        "`/usr/share/licenses/pocketcargo-tools/alpine-packages.txt` and remain in",
        "the image metadata at `/lib/apk/db/installed`.",
        "",
        "| Alpine package | License metadata |",
        "| --- | --- |",
    ])
    for name, license_id in ALPINE_PACKAGES:
        lines.append(f"| `{name}` | {license_id} |")
    lines.extend([
        "",
        "Alpine source packages and build recipes are available from the Alpine",
        "aports repository: https://gitlab.alpinelinux.org/alpine/aports/-/tree/3.22-stable",
        "(origin names are recorded in `alpine-packages.txt`).",
        "",
        "### Alpine license texts",
        "",
    ])
    for label, filename, scope in ALPINE_LICENSE_TEXTS:
        text = normalize_text((STATIC_LICENSES / filename).read_text(encoding="utf-8"))
        lines.extend([
            f"#### {label} ({scope})",
            "",
            fenced(text),
            "",
        ])

    lines.extend([
        "## Control-plane base image",
        "",
        "The `pocketcargo` control-plane image uses",
        "`gcr.io/distroless/static-debian12:nonroot`. License and notice files for",
        "the Distroless/Debian base layer remain in the base image as published by",
        "the upstream Distroless project",
        "(https://github.com/GoogleContainerTools/distroless). PocketCargo also",
        "copies its LICENSE and this notice file to",
        "`/usr/share/licenses/pocketcargo/`.",
        "",
        "## PocketBase application images",
        "",
        "The optional `ghcr.io/pocketcargo/pocketbase` application image is built",
        "from the official PocketBase release binary (MIT; Copyright (c) 2022 -",
        "present, Gani Georgiev) on `gcr.io/distroless/static-debian12`. Its",
        "notices and upstream license are shipped in the `pocketbase-image`",
        "repository at `/usr/share/doc/pocketbase/LICENSE.md`.",
        "",
    ])
    return "\n".join(lines).rstrip() + "\n"


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", default=str(DEFAULT_OUTPUT))
    parser.add_argument("--check", action="store_true", help="fail if the existing file differs")
    args = parser.parse_args()
    generated = generate()
    output = Path(args.output)
    if args.check:
        if not output.is_file() or output.read_text(encoding="utf-8") != generated:
            print(f"{output} is out of date; run python3 scripts/release/generate_notices.py", file=sys.stderr)
            return 1
        print(f"{output} is up to date")
        return 0
    output.write_text(generated, encoding="utf-8")
    print(f"wrote {output} ({len(generated.encode('utf-8'))} bytes)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

import argparse
import hashlib
import io
import json
from pathlib import Path
import tempfile
import tarfile
import unittest
import zipfile

import bundle


class ReleaseBundleTests(unittest.TestCase):
    def test_ui_archive_is_deployable_without_a_build_runtime(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            build = root / "build"
            build.mkdir()
            (build / "index.html").write_text("<script src='/pc-config.js'></script>")
            (build / "pc-config.js").write_text("window.POCKETCARGO_CONFIG={};")
            (build / "_app").mkdir()
            (build / "_app/main.js").write_text("fixture")
            archive = bundle.package_frontend(build, root, "v1.2.3")
            with zipfile.ZipFile(archive) as package:
                self.assertEqual(set(package.namelist()), {"index.html", "pc-config.js", "_app/main.js", "LICENSE", "THIRD_PARTY_NOTICES.md", "README.md"})
            (build / "escape").symlink_to(root / "elsewhere")
            with self.assertRaises(ValueError):
                bundle.package_frontend(build, root, "v1.2.3")

    def test_version_must_be_immutable(self):
        for invalid in ["latest", "dev", "../v1.2.3", "v1.2", "v1.2.3-01"]:
            with self.assertRaises(ValueError):
                bundle.canonical_version(invalid)
        self.assertEqual(bundle.canonical_version("1.2.3-rc.1"), "v1.2.3-rc.1")

    def test_litestream_archive_cannot_extract_a_link(self):
        with tempfile.TemporaryDirectory() as directory:
            archive = Path(directory) / "ls.tar.gz"
            with tarfile.open(archive, "w:gz") as stream:
                entry = tarfile.TarInfo("litestream")
                entry.type = tarfile.SYMTYPE
                entry.linkname = "/outside"
                stream.addfile(entry)
            with self.assertRaises(ValueError):
                bundle.extract_litestream(archive, Path(directory) / "output")

    def test_final_manifest_uses_registry_digest_and_complete_checksums(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "release").mkdir()
            binary = root / "release/pocketcargo-linux-amd64"
            binary.write_bytes(b"fixture executable")
            (root / "release-metadata.json").write_text(json.dumps({"version": "v1.2.3", "repository": "PocketCargo/pocketcargo"}))
            artifact = {"url": "https://download.example/docker.tgz", "sha256": "a" * 64}
            dependencies = root / "dependencies.json"
            dependencies.write_text(json.dumps({"docker": artifact, "rootless": artifact}))
            args = argparse.Namespace(dist=str(root), dependencies=str(dependencies), tools_image="ghcr.io/pocketcargo/pocketcargo-tools@sha256:" + "b" * 64, tools_archive=None, download_base=None)
            bundle.finalize(args)
            manifest_path = root / "release/pocketcargo-install-linux-amd64.json"
            manifest = json.loads(manifest_path.read_text())
            self.assertEqual(manifest["binary"]["sha256"], hashlib.sha256(binary.read_bytes()).hexdigest())
            self.assertIn("/v1.2.3/pocketcargo-linux-amd64", manifest["binary"]["url"])
            self.assertEqual(manifest["tools_image"], args.tools_image)
            lines = (root / "release/checksums.txt").read_text().splitlines()
            self.assertEqual({line.split("  ")[1] for line in lines}, {"pocketcargo-linux-amd64", "install.sh", manifest_path.name})
            install_script = (root / "release/install.sh").read_text()
            self.assertIn("v1.2.3", install_script)
            self.assertNotIn("__POCKETCARGO_INSTALL_VERSION__", install_script)
            self.assertNotIn("exec <&3", install_script)
            self.assertIn("</dev/tty", install_script)
            self.assertTrue((root / "release/install.sh").stat().st_mode & 0o111)
            args.tools_image = "ghcr.io/pocketcargo/pocketcargo-tools:latest"
            with self.assertRaises(ValueError):
                bundle.finalize(args)


if __name__ == "__main__":
    unittest.main()

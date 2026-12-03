import hashlib
import importlib.util
import json
import tempfile
import unittest
import zipfile
from pathlib import Path

SPEC = importlib.util.spec_from_file_location("shiori_release", Path(__file__).with_name("shiori_release.py"))
release = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(release)

IMAGE = "ghcr.io/xiaotwu/shiori@sha256:" + "a" * 64
MANIFEST = {"manifests": [
    {"digest": "sha256:" + "1" * 64, "platform": {"os": "linux", "architecture": "amd64"}},
    {"digest": "sha256:" + "2" * 64, "platform": {"os": "linux", "architecture": "arm64"}},
    {"digest": "sha256:" + "3" * 64, "platform": {"os": "unknown", "architecture": "unknown"}},
]}


class BundleTests(unittest.TestCase):
    def test_small_bundle_runs_the_published_image(self):
        with tempfile.TemporaryDirectory() as out:
            small, full, lock = release.bundles("1.1.0", IMAGE, MANIFEST, Path(out))
            with zipfile.ZipFile(small) as archive:
                self.assertEqual(sorted(archive.namelist()), ["shiori/INSTALL.md", "shiori/compose.yaml"])
                compose = archive.read("shiori/compose.yaml").decode()
                install = archive.read("shiori/INSTALL.md").decode()
            self.assertIn(f'image: "${{SHIORI_IMAGE:-{IMAGE}}}"', compose)
            self.assertNotIn("build:", compose)
            self.assertNotIn("shiori-server:local", compose)
            self.assertIn("docker compose up -d --wait", compose)
            self.assertIn("docker compose up -d --wait", install)

            with zipfile.ZipFile(full) as archive:
                env = archive.read("shiori/.env.example").decode()
                self.assertIn("shiori/docker-compose.yml", archive.namelist())
            self.assertTrue(env.endswith(f"SHIORI_IMAGE={IMAGE}\n"))

            locked = json.loads(lock.read_text())
            self.assertEqual(locked["platforms"], {
                "linux/amd64": "sha256:" + "1" * 64,
                "linux/arm64": "sha256:" + "2" * 64,
            })

    def test_bundles_are_reproducible(self):
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            a = release.bundles("1.1.0", IMAGE, MANIFEST, Path(first))
            b = release.bundles("1.1.0", IMAGE, MANIFEST, Path(second))
            for left, right in zip(a, b):
                self.assertEqual(left.read_bytes(), right.read_bytes(), left.name)

    def test_rejects_bad_versions_and_images(self):
        with tempfile.TemporaryDirectory() as out:
            for version in ("v1.1.0", "1.1", "1.1.0;rm"):
                with self.assertRaises(release.ReleaseError):
                    release.bundles(version, IMAGE, None, Path(out))
            with self.assertRaises(release.ReleaseError):
                release.bundles("1.1.0", "ghcr.io/x/shiori:latest$(id)", None, Path(out))

    def test_packager_notices_a_changed_compose_file(self):
        with self.assertRaises(release.ReleaseError):
            release.small_compose("services: {}\n", IMAGE)

    def test_checksums_cover_every_asset(self):
        with tempfile.TemporaryDirectory() as out:
            directory = Path(out)
            (directory / "a.zip").write_bytes(b"alpha")
            (directory / "b.dmg").write_bytes(b"beta")
            sums = release.checksums(directory).read_text().splitlines()
            self.assertEqual(sums, [
                f"{hashlib.sha256(b'alpha').hexdigest()}  a.zip",
                f"{hashlib.sha256(b'beta').hexdigest()}  b.dmg",
            ])
            # Running it again does not checksum the old SHA256SUMS.
            self.assertEqual(release.checksums(directory).read_text().splitlines(), sums)


if __name__ == "__main__":
    unittest.main()

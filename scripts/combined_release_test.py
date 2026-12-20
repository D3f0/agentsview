"""Behavior checks for the combined release's exact-head artifact gate."""
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest

from build_wheels import build_all_wheels

SCRIPT = Path(__file__).with_name("combined_release.py")
SOURCE = "0123456789abcdef0123456789abcdef01234567"
TAG = "v0.52.0-bob-infinitary.1"
PACKAGE = "0.52.0+bob.infinitary.1"


class CombinedReleaseTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.directory = Path(scratch.name)

    def invoke(self, command, *args):
        return subprocess.run(
            [sys.executable, str(SCRIPT), command, "--source", SOURCE, *args],
            capture_output=True, text=True, check=False,
            env={**os.environ, "GITHUB_ENV": str(self.directory / "environment")},
        )

    def test_prepare_names_a_distinct_distribution(self):
        prepared = self.invoke("prepare", "--os", "windows", "--architecture", "arm64")
        self.assertEqual(prepared.returncode, 0, prepared.stderr)
        env = dict(line.split("=", 1) for line in (self.directory / "environment").read_text().splitlines())
        self.assertEqual(env["RELEASE_TAG"], TAG)
        self.assertEqual(env["PACKAGE_VERSION"], PACKAGE)
        self.assertEqual(env["WHEEL_TAG"], "win_arm64")

    def test_verify_rejects_old_api_even_with_valid_checksums(self):
        binary = b"Example release binary"
        path = self.directory / f"agentsview_{PACKAGE}_linux_amd64.tar.gz"
        with tarfile.open(path, "w:gz") as archive:
            member = tarfile.TarInfo("agentsview")
            member.size = len(binary)
            archive.addfile(member, io.BytesIO(binary))
        build_all_wheels(self.directory, self.directory, PACKAGE, "Example")
        prepared = self.invoke("prepare", "--os", "linux", "--architecture", "amd64")
        self.assertEqual(prepared.returncode, 0, prepared.stderr)
        env_file = self.directory / "environment"
        env = dict(line.split("=", 1) for line in env_file.read_text().splitlines())
        env_file.unlink()
        versions = {"api_version": int(env["API_VERSION"]), "data_version": int(env["DATA_VERSION"])}
        runtime = {"version": TAG, "commit": SOURCE, **versions}
        build = {
            "tag": TAG, "package_version": PACKAGE, "source_sha": SOURCE, "workflow_sha": SOURCE,
            "operating_system": "linux", "architecture": "amd64", "glibc_max": "2.28",
            "binary_sha256": hashlib.sha256(binary).hexdigest(), **versions,
            "archive_runtime": runtime, "wheel_runtime": runtime.copy(),
        }
        build_file = self.directory / "BUILD-linux-amd64.json"
        manifest = self.directory / "SHA256SUMS-linux-amd64"

        def verify():
            build_file.write_text(json.dumps(build))
            manifest.write_text("".join(
                f"{hashlib.sha256(file.read_bytes()).hexdigest()}  {file.name}\n"
                for file in sorted(self.directory.iterdir()) if file != manifest
            ))
            return self.invoke("verify", "--os", "linux", "--architecture", "amd64", "--directory", str(self.directory))

        verified = verify()
        self.assertEqual(verified.returncode, 0, verified.stderr)
        self.assertEqual(len(json.loads(verified.stdout)), 4)
        build["wheel_runtime"]["api_version"] = 34
        rejected = verify()
        self.assertNotEqual(rejected.returncode, 0)
        self.assertIn("runtime contracts differ", rejected.stderr)


if __name__ == "__main__":
    unittest.main()

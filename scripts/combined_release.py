"""Verify and publish a new six-platform Bob and Infinitary prerelease."""
from __future__ import annotations

import argparse
from email.parser import Parser
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import tarfile
import zipfile

RELEASE_TAG = "v0.52.0-bob-infinitary.1"
SOURCE_ROOT = Path(__file__).resolve().parents[1]


def code_versions(root: Path = SOURCE_ROOT) -> dict[str, int]:
    owners = {
        "api_version": ("internal/server/server.go", "APIVersion"),
        "data_version": ("internal/db/db.go", "dataVersion"),
    }
    versions = {}
    for field, (path, name) in owners.items():
        matches = re.findall(rf"^\s*{name}\s*=\s*(\d+)[^\S\n]*$", (root / path).read_text(encoding="utf-8"), re.M)
        if len(matches) != 1:
            raise ValueError(f"Expected one integer declaration of {name} in {path}")
        versions[field] = int(matches[0])
    return versions


def release_parameters(source: str) -> dict[str, str]:
    if not re.fullmatch(r"[0-9a-f]{40}", source):
        raise ValueError("Source must identify one exact 40-character commit")
    match = re.fullmatch(r"v(\d+\.\d+\.\d+)-bob-infinitary\.(\d+)", RELEASE_TAG)
    if match is None:
        raise ValueError("Unsupported combined release tag")
    return {"tag": RELEASE_TAG, "source": source, "package": f"{match[1]}+bob.infinitary.{match[2]}"}


def platform_parameters(architecture: str, operating_system: str) -> dict[str, str]:
    if architecture not in ("arm64", "amd64") or operating_system not in ("darwin", "linux", "windows"):
        raise ValueError("Unsupported release platform")
    wheel_arch = "x86_64" if architecture == "amd64" else "arm64"
    if operating_system == "linux":
        wheel_tag = "manylinux_2_28_" + ("x86_64" if architecture == "amd64" else "aarch64")
    elif operating_system == "windows":
        wheel_tag = "win_" + architecture
    else:
        wheel_tag = f"macosx_13_0_{wheel_arch}"
    return {
        "wheel_tag": wheel_tag,
        "build_name": f"BUILD-{operating_system}-{architecture}.json",
        "manifest": f"SHA256SUMS-{operating_system}-{architecture}",
        "archive_suffix": "zip" if operating_system == "windows" else "tar.gz",
    }


def verify_artifacts(directory: Path, source: str, architecture: str, operating_system: str) -> dict[str, str]:
    params = release_parameters(source)
    platform = platform_parameters(architecture, operating_system)
    wheel_tag = platform["wheel_tag"]
    build_name = platform["build_name"]
    manifest = platform["manifest"]
    names = {
        f"agentsview_{params['package']}_{operating_system}_{architecture}.{platform['archive_suffix']}",
        f"agentsview-{params['package']}-py3-none-{wheel_tag}.whl",
        build_name,
    }
    if {p.name for p in directory.iterdir()} != names | {manifest}:
        raise ValueError("Artifact inventory is missing files or contains stale files")
    hashes: dict[str, str] = {}
    for line in (directory / manifest).read_text().splitlines():
        digest, name = line.split("  ", 1)
        if name not in names or name in hashes or not re.fullmatch(r"[0-9a-f]{64}", digest):
            raise ValueError("Invalid or duplicate checksum entry")
        actual = hashlib.sha256((directory / name).read_bytes()).hexdigest()
        if actual != digest:
            raise ValueError(f"Checksum mismatch: {name}")
        hashes[name] = digest
    if set(hashes) != names:
        raise ValueError("Checksum manifest does not cover the artifact inventory")
    build = json.loads((directory / build_name).read_text())
    versions = code_versions()
    expected = {"tag": params["tag"], "source_sha": source, "package_version": params["package"],
                **versions, "architecture": architecture, "workflow_sha": source, "operating_system": operating_system}
    if operating_system == "darwin":
        expected["minos"] = "13.0"
    elif operating_system == "linux":
        glibc = build.get("glibc_max", "")
        if not re.fullmatch(r"\d+\.\d+", glibc) or not (2, 0) <= tuple(map(int, glibc.split("."))) <= (2, 28):
            raise ValueError("Build glibc requirement exceeds the manylinux 2.28 wheel contract")
    if any(build.get(key) != value for key, value in expected.items()):
        raise ValueError("Build provenance does not match the requested source and contracts")
    runtime = {"version": params["tag"], "commit": source, **versions}
    for key in ("archive_runtime", "wheel_runtime"):
        if any(build.get(key, {}).get(field) != value for field, value in runtime.items()):
            raise ValueError("Native archive and wheel runtime contracts differ from the release")
    binary_name = "agentsview.exe" if operating_system == "windows" else "agentsview"
    archive = directory / f"agentsview_{params['package']}_{operating_system}_{architecture}.{platform['archive_suffix']}"
    if operating_system == "windows":
        with zipfile.ZipFile(archive) as native:
            if native.namelist() != [binary_name]:
                raise ValueError("Native archive inventory is invalid")
            binary = native.read(binary_name)
    else:
        with tarfile.open(archive, "r:gz") as native:
            members = native.getmembers()
            if len(members) != 1 or members[0].name != binary_name or not members[0].isfile():
                raise ValueError("Native archive inventory is invalid")
            binary = native.extractfile(members[0]).read()
    wheel = directory / f"agentsview-{params['package']}-py3-none-{wheel_tag}.whl"
    with zipfile.ZipFile(wheel) as packaged:
        if len(packaged.namelist()) != len(set(packaged.namelist())):
            raise ValueError("Wheel contains duplicate entries")
        info = f"agentsview-{params['package']}.dist-info"
        metadata = Parser().parsestr(packaged.read(f"{info}/METADATA").decode())
        tags = Parser().parsestr(packaged.read(f"{info}/WHEEL").decode()).get_all("Tag")
        if metadata["Name"] != "agentsview" or metadata["Version"] != params["package"] or tags != [f"py3-none-{wheel_tag}"]:
            raise ValueError("Wheel metadata differs from the release contract")
        if packaged.read(f"agentsview/bin/{binary_name}") != binary:
            raise ValueError("Wheel binary differs from the verified native archive")
    if hashlib.sha256(binary).hexdigest() != build.get("binary_sha256"):
        raise ValueError("Binary digest differs from runtime provenance")
    hashes[manifest] = hashlib.sha256((directory / manifest).read_bytes()).hexdigest()
    return hashes


def gh(*args: str, payload: dict | None = None) -> object:
    command = ["gh", *args]
    if payload is not None:
        command += ["--input", "-"]
    result = subprocess.run(command, input=json.dumps(payload) if payload is not None else None,
                            text=True, capture_output=True)
    if result.returncode:
        raise RuntimeError(f"GitHub API request failed: {result.stderr.strip()} {result.stdout.strip()}")
    return json.loads(result.stdout) if result.stdout.strip() else None


def publish(directory: Path, source: str, repo: str) -> None:
    hashes = verify_full_artifacts(directory, source)
    params = release_parameters(source)
    tag = params["tag"]

    def check_tag():
        ref = gh("api", f"repos/{repo}/git/ref/tags/{tag}")
        if ref["object"]["type"] != "commit" or ref["object"]["sha"] != source:
            raise ValueError("Release tag does not identify the verified source commit")

    check_tag()
    pages = gh("api", f"repos/{repo}/releases?per_page=100", "--paginate", "--slurp")
    if any(release["tag_name"] == tag for page in pages for release in page):
        raise ValueError("Release already exists; refusing to overwrite its assets")
    versions = code_versions()
    body = (f"Bob CLI, IDE and SQLite history and Infinitary Pi session transcripts, "
            f"built from `{source}`. API {versions['api_version']}; data version {versions['data_version']}. "
            "Back up the archive before upgrading.\n\n"
            "Each of the six native platforms includes a CLI archive, wheel, build metadata and SHA-256 manifest. "
            "Linux requires glibc 2.28 or later. macOS 13 or later binaries are ad-hoc signed, not notarized. "
            "Windows binaries are not Authenticode signed. No PyPI publication or desktop installers.\n")
    wheel_urls = []
    for operating_system in ("darwin", "linux", "windows"):
        for architecture in ("arm64", "amd64"):
            platform = platform_parameters(architecture, operating_system)
            wheel = f"agentsview-{params['package']}-py3-none-{platform['wheel_tag']}.whl"
            url = f"https://github.com/{repo}/releases/download/{tag}/{wheel.replace('+', '%2B')}"
            wheel_urls.append(url)
            body += f"\n{operating_system} {architecture}:\n```bash\nuvx --from '{url}' agentsview --version\n```\n"
    release = gh("api", f"repos/{repo}/releases", "--method", "POST", payload={
        "tag_name": tag, "target_commitish": source, "name": f"AgentsView {tag} — Bob and Infinitary",
        "body": body, "draft": True, "prerelease": True})
    if not release["draft"] or not release["prerelease"] or release["tag_name"] != tag or release["assets"]:
        raise ValueError("New draft release state is not safe for upload")
    subprocess.run(["gh", "release", "upload", tag, "--repo", repo,
                    *[str(directory / name) for name in sorted(hashes)]], check=True)
    uploaded = gh("api", f"repos/{repo}/releases/{release['id']}")
    if not uploaded["draft"] or not uploaded["prerelease"] or uploaded["tag_name"] != tag or uploaded.get("body") != body:
        raise ValueError("Uploaded draft metadata changed before publication")
    verified = verify_remote_assets(uploaded["assets"], hashes, "github.com", repo)
    check_tag()
    published = gh("api", f"repos/{repo}/releases/{release['id']}", "--method", "PATCH",
                   payload={"draft": False, "prerelease": True, "make_latest": "false"})
    if (published["draft"] or not published["prerelease"] or published["tag_name"] != tag
            or published.get("body") != body
            or {asset["name"]: asset["id"] for asset in published["assets"]} != verified
            or len(published["assets"]) != len(verified)):
        raise ValueError("Release was not published safely as a prerelease")
    print(json.dumps({"release_url": published["html_url"], "wheel_urls": wheel_urls,
                      "source_sha": source, "asset_count": len(hashes)}, indent=2))


def verify_full_artifacts(directory: Path, source: str) -> dict[str, str]:
    params = release_parameters(source)
    hashes: dict[str, str] = {}
    with tempfile.TemporaryDirectory(prefix="combined-release-verify-", dir=directory.resolve().parent) as temporary:
        for operating_system in ("darwin", "linux", "windows"):
            for architecture in ("arm64", "amd64"):
                platform = platform_parameters(architecture, operating_system)
                names = {
                    f"agentsview_{params['package']}_{operating_system}_{architecture}.{platform['archive_suffix']}",
                    f"agentsview-{params['package']}-py3-none-{platform['wheel_tag']}.whl",
                    platform["build_name"], platform["manifest"],
                }
                selected = Path(temporary) / f"{operating_system}-{architecture}"
                selected.mkdir()
                for name in names:
                    artifact = directory / name
                    if not artifact.is_file():
                        raise ValueError("Six-platform artifact inventory is missing files")
                    os.link(artifact, selected / name)
                hashes.update(verify_artifacts(selected, source, architecture, operating_system))
    if {path.name for path in directory.iterdir()} != set(hashes) or len(hashes) != 24:
        raise ValueError("Six-platform artifact inventory contains stale or unexpected files")
    return hashes


def verify_remote_assets(assets: list[dict], hashes: dict[str, str], host: str, repo: str,
                         *, complete: bool = True) -> dict[str, int]:
    names = [asset["name"] for asset in assets]
    if (len(names) != len(set(names)) or not set(names) <= set(hashes)
            or (complete and set(names) != set(hashes))):
        raise ValueError("Remote release asset inventory differs from verified local artifacts")
    verified: dict[str, int] = {}
    for asset in assets:
        name = asset["name"]
        digest = asset.get("digest")
        if digest is not None:
            if digest != "sha256:" + hashes[name]:
                raise ValueError(f"Checksum mismatch for remote asset: {name}")
        else:
            with tempfile.TemporaryFile() as downloaded:
                result = subprocess.run([
                    "gh", "api", f"repos/{repo}/releases/assets/{asset['id']}",
                    "--hostname", host, "--header", "Accept: application/octet-stream",
                ], stdout=downloaded, stderr=subprocess.PIPE)
                if result.returncode:
                    raise RuntimeError(f"GitHub asset download failed: {result.stderr.decode().strip()}")
                downloaded.seek(0)
                actual = hashlib.sha256()
                while chunk := downloaded.read(1024 * 1024):
                    actual.update(chunk)
                if actual.hexdigest() != hashes[name]:
                    raise ValueError(f"Checksum mismatch for downloaded remote asset: {name}")
        verified[name] = asset["id"]
    return verified


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=("prepare", "verify", "publish"))
    parser.add_argument("--source", required=True)
    parser.add_argument("--directory", type=Path, default=Path("artifacts"))
    parser.add_argument("--architecture", choices=("arm64", "amd64"))
    parser.add_argument("--os", choices=("darwin", "linux", "windows"))
    args = parser.parse_args()
    params = release_parameters(args.source)
    if args.command == "publish":
        publish(args.directory, args.source, os.environ["GH_REPO"])
        return
    if not args.architecture or not args.os:
        parser.error("prepare and verify require --architecture and --os")
    if args.command == "verify":
        print(json.dumps(verify_artifacts(args.directory, args.source, args.architecture, args.os), indent=2))
        return
    platform = platform_parameters(args.architecture, args.os)
    with open(os.environ["GITHUB_ENV"], "a", encoding="utf-8") as output:
        values = {"RELEASE_TAG": params["tag"], "PACKAGE_VERSION": params["package"], "SOURCE_SHA": args.source,
                  "WHEEL_TAG": platform["wheel_tag"], "BUILD_MANIFEST": platform["build_name"],
                  "CHECKSUM_MANIFEST": platform["manifest"], "ARCHIVE_SUFFIX": platform["archive_suffix"],
                  **{key.upper(): value for key, value in code_versions().items()}}
        for key, value in values.items():
            print(f"{key}={value}", file=output)


if __name__ == "__main__":
    main()

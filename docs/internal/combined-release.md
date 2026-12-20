# Bob and Infinitary prerelease

The combined distribution builds the AgentsView CLI for macOS, Linux and
Windows on AMD64 and ARM64. Each platform produces an archive, a Python wheel,
build provenance and a checksum manifest. It builds with CGO and SQLite FTS5.
Linux wheels require glibc 2.28 or later. macOS binaries require macOS 13 or
later and are ad-hoc signed, not notarized. Windows binaries are unsigned.

Pull requests against `base/v0.52.0` build and smoke-test the exact PR head
without release write access. The smoke checks import synthetic Bob and
Infinitary sessions into an isolated archive. They run the extracted CLI and
the installed wheel and compare their API and archive versions with the source
constants. The ordinary `CI gate` remains separate.

After review and merge, release authorization is a separate step. Use the new
lightweight tag `v0.52.0-bob-infinitary.1` on the validated merged revision to
trigger publication. The workflow requires the tagged commit to be on the
release branch and all six platform builds to pass. The publisher verifies
all 24 assets and refuses to update any existing release. It uploads to a new
draft, checks the uploaded asset digests, then publishes it as a prerelease
without making it the latest release. If an upload leaves a draft, inspect it
before taking any further action. Never move an existing tag or overwrite an
existing asset.

This is a fork distribution: wheels are release assets, not PyPI uploads, and
the packaged CLI does not install updates from the upstream release channel.

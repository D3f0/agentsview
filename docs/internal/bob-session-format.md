# Bob session format

- **Compatibility source:** The
  [previous Bob parser](https://github.com/D3f0/agentsview/tree/212ec1e59948b44226aedb670f71d7753e8f7978/internal/parser)
  records the legacy formats. The Bob 1 fixtures retain the donor's recorded
  shapes, not an independently verified producer schema.
- **Format:** Bob 1 CLI writes chat snapshots under `.bob/tmp/**/chats/`. Bob 1
  IDE writes API and UI transcript companions under `tasks/<task-id>/`. Bob 2
  CLI uses `.bob/db/bob.db`. The shipped `@ibm/bob` 2.1.0 bundle
  (`dist/bob.js`, SHA-256
  `aacb0eb6541cf9a79a778d39a884cf2e8aca34d379c1bc223a9f8a802f10f2d2`) confirms
  schema 18, task `directory`, `env` and `costs`, and serialized assistant
  `reasoning` and message `_meta.spend`. Reverified 2026-12-17.
- **Evidence:** `no-public-source`. The shipped CLI bundle is direct producer
  evidence for SQLite; no public schema is cited for the legacy formats.
- **Usage:** CLI JSON messages report token categories. IDE UI records supply
  tool and request data alongside the API transcript. SQLite task costs take
  precedence over calculated message costs when reported.
- **AgentsView:** `internal/parser/bob.go`, `bob_legacy.go`, and `bob_ide.go`.
  Use `BOB_DIR` or `[agents.bob] dirs` to override discovery. JSON snapshot
  filenames remain session identities even when snapshots share a native task
  ID.
- **Archive contract:** On the v0.52.0 fork, data version 229 refreshes Bob and
  the providers affected by earlier fork version collisions: Antigravity,
  Antigravity CLI, and DeepSeek Harness. The upgrade retains history whose
  source is missing. Keep an untouched backup for rollback to an older build.

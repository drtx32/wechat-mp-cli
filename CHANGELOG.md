# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Draft create/update accept normalized 2.35:1 and 1:1 cover crops using WeChat's documented cover-info payload.
- Permanent voice, video, and thumbnail upload complements the existing permanent-image workflow.
- Opt-in MCP media output for supported image/audio downloads; default JSON and file output remain supported.
- Materials, drafts and published lists support bounded automatic page traversal and resumable offsets.
- Read-only message and interface analytics and Official Account draft product-card lookup. No private-message send or inbox access.


- **`auth` command group — guided sign-in and the account roster.**
  `auth login` gives a `gh auth login`-shaped walkthrough for an Official
  Account credential: it points at the WeChat console, asks for the AppID and
  the AppSecret (the secret input is hidden), verifies them with a **fresh**
  token request over the same transport and proxy the business commands use,
  and saves them through the existing account configuration and OS-keyring
  storage. `auth list`, `auth status`, `auth switch` and `auth logout`
  complete the roster: list the configured accounts, inspect the sign-in state
  of one or all of them, switch the default account, and forget a stored
  credential (and its cached token) without dropping the account.
- **WeChat 40164 (caller IP not in the API allowlist) diagnostics.** When
  WeChat rejects the caller IP, the CLI parses the address **WeChat itself
  observed**, shows it prominently, offers to copy it to the clipboard, points
  at 我的业务与服务 → 公众号 → IP 白名单 in the console, and retries once the
  operator confirms the allowlist update. A changed address is reported
  explicitly. A generic public-IP lookup is never substituted for the
  WeChat-observed address, and no address is claimed when WeChat returned none.
- **`doctor --network`** probes the WeChat API and reports whether the caller
  IP is allowlisted, with the observed address, the console URL, the
  remediation, and the effective (redacted) proxy. The optional
  `--public-ip` lookup is reported separately from the WeChat-observed
  address. The verdict is graded by the evidence behind it and
  `whitelist_probe` names that evidence: `blocked` (WeChat returned 40164),
  `not_blocked` (a request that carried the AppID was not rejected by the
  allowlist), `allowed` (a credentialed request succeeded) or `unknown` (no
  conclusive evidence). `--app-id` judges one AppID's allowlist without a
  secret, for the case where no account is configured yet.
- **Per-account API proxy.** An account can carry its own proxy
  (`setup account add --proxy`, `auth login --proxy`), so two accounts can use
  different egress paths — and therefore different allowlisted source IPs —
  without colliding. The global proxy stays the default for accounts without
  an override. Every business command now builds its client from the resolved
  account, so the token fetch and the API call leave through the SAME path.

### Changed

- The 40164 error envelope now carries `observed_source_ip`,
  `console_url`, `whitelist_state` and `remediation`, so an agent can act on
  the allowlist problem without scraping the message text.
- Proxy URLs are redacted wherever they are reported (a proxy URL may carry a
  password), including in the `setup proxy set` dry-run preview.
- Configuration and token-cache writes are now atomic and serialized across
  processes: the read-modify-write cycle runs under a lock and the file is
  replaced by a rename, so a concurrent `auth login` and a token refresh can
  no longer drop an account.
- A timeout now reports `E_TIMEOUT` (exit 8) instead of a generic network
  error.
- **A proxy password is now stored encrypted, next to the URL.** SEC-SPEC §4
  says the config file holds zero secrets, so the password is split off the
  proxy URL and stored as `proxy_password_enc` (the scheme, host, port and
  username stay readable), for the global proxy, the per-account proxy and the
  staged sign-in record. A legacy plaintext entry keeps working until the
  next save migrates it. **Rollback limit:** the encrypted field is only
  understood by this version and later — a CLI older than this one reads the
  URL without its password, so the proxy rejects the connection (407), and
  its next configuration write drops the unknown field, so the password has to
  be re-entered with `setup proxy set --url …`. Keep the proxy URL with its
  password at hand before downgrading.

### Fixed

- Restore native MCP PNG/JPEG downloads when WeChat omits the response Content-Type. Image checks, the inline size limit, and explicit file output remain in effect.
- Serialize config, token-cache and pending-login lock recovery across CLI
  processes so inspecting an abandoned marker cannot interrupt a newer writer.

- **A proxy password can no longer leak into the account roster.**
  `PublicAccounts` printed the per-account and effective proxy verbatim, so a
  proxy URL of the form `http://user:password@host` reached stdout — in
  `auth list`, `auth status`, `setup account list`, `context` and the
  `setup account add` dry-run preview. Every proxy URL is now redacted at the
  source (`config.RedactProxy`), including the ones a URL parser rejects.
- **The staged access token is no longer written in clear text.**
  `pending-login.json` held the verification token in a plaintext
  `access_token` field. It is now encrypted with the same machine-bound key
  as the staged AppSecret (`access_token_enc`), so the file no longer carries
  a usable bearer credential.
- **Confirming a sign-in no longer extends the token's lifetime.** The token
  cached at the `--confirm` step got a fresh `now + expires_in` deadline, so a
  slow confirmation handed out a token that outlived what WeChat granted. The
  absolute deadline is now fixed when the token is minted and carried in the
  staged record; a token that expired before the confirmation is not cached
  at all.
- **`doctor --network` no longer claims the allowlist passed from a
  credential-free probe.** A request without an AppID makes WeChat evaluate
  no allowlist at all, so its answer proved nothing about the account. Such a
  probe now reports `whitelist_state: "unknown"` and a `warn` check; only a
  40164 (`blocked`) or a credentialed request (`allowed` / `not_blocked`) is
  conclusive.
- **`doctor --network` no longer reports a stale error next to a passed
  verdict.** When the credentialed probe succeeded, the `errcode`/`errmsg` of
  the earlier credential-free stage stayed in the output, so a passing
  diagnosis still carried an error code from the probe that preceded it. The
  success path clears both fields.
- **`doctor --network` no longer credits one account's credential to another
  app_id.** With an explicit `--app-id` that is not the resolved account's
  AppID, the credentialed probe ran with the account's own secret and
  reported its result as the verdict for the requested app_id — through that
  account's egress path, no less. The credentialed probe now only judges the
  AppID the verdict is about; for another AppID it is skipped and the note
  says why, so the verdict rests on the AppID probe alone.
- **Signing one alias out no longer takes another alias's credential with
  it.** The stored secret is keyed by app_id, so every alias of the same
  Official Account shares ONE entry. A configuration in which one alias held
  no credential dropped that shared entry on every save — and the roster
  order decided whether the account that still needed it lost it. The stored
  secret is now dropped only when no alias of that app_id holds a credential
  any more: on save, on sign-out and on purge.
- **A live holder of the state lock no longer loses it to a competing
  writer.** The lock marker used to be reclaimed on age alone, so a
  configuration update that took longer than five seconds — `config.Update`
  holds the lock across keyring reads and writes, and the macOS keychain can
  wait for a human authorization for minutes — had its lock taken away. Two
  writers then saved configurations derived from different snapshots and an
  account was silently lost. The owner now heartbeats its marker while it
  works, so the timestamp says "is the owner still there?" instead of "when
  did it start?". A waiter that gives up leaves the marker's owner alone, a
  crashed owner is recovered once its marker goes stale, and an owner never
  removes a lock that was taken over by somebody else.

## [1.0.12] - 2026-08-26

### Security

- Raise the Go toolchain to 1.26.6 to clear four reachable Go standard-library
  vulnerabilities reported by `govulncheck`: GO-2026-6218 (`net/url`),
  GO-2026-6090 (`crypto/tls`), GO-2026-5972 (`encoding/asn1`), and
  GO-2026-5026 (`net/http`).
- Bump `github.com/sigstore/sigstore-go` to 1.3.0, which carries
  `google.golang.org/grpc` up to 1.82.1 and clears GO-2026-6061.
- Bump `golang.org/x/image` to 0.45.0, clearing two reachable findings in the
  BMP/TIFF/WebP decoders that `internal/images` registers for media upload.
- CI now runs `govulncheck ./...` in the Lint job, fail-closed. SEC-SPEC §5 was
  tightened to require a dependency audit for every ecosystem a tool ships in;
  this one ships as a Go binary and an npm wrapper, and only the wrapper was
  ever audited, so the Go module's own dependencies went unscanned.

### Changed

- Sync the vendored spec to `ai-native-cli-spec@v1.6.0`. Besides the audit rule
  above, CLI-SPEC §14 now states the `update` final-state contract explicitly:
  the idempotent no-op check runs before any package-manager command, and both
  successful and no-op results report `current_version == target_version` with
  `update_available: false`.
- Sync the vendored spec to `ai-native-cli-spec@v1.6.1`. `gen-contract.js` no
  longer falls back to unformatted output when its source formatter is missing:
  the generated bytes are what `check-spec.js` byte-compares against, so a
  silent fallback made a fail-closed drift guard answer differently depending on
  what was installed. A missing formatter is now an error with exit 2.
- `CONTRIBUTING.md` no longer carries the instantiation template's leftovers:
  the `keep ONE block below, delete the others` instruction, the commented-out
  Python variant, and a command table listing both Go and Python toolchains for
  a Go-only repo.

### Fixed

- The CI job that runs `check-spec.js` now sets up Go. It had Node only and
  worked purely because the GitHub runner image happens to preinstall Go — one
  image change away from every Go tool in the fleet reporting phantom contract
  drift at once. The codegen verifier now gets the codegen's own toolchain.
- **The release path now gates on the same checks as the merge path.**
  `release.yml` re-ran formatting, vet and tests at tag time but never ran
  `govulncheck` or `check-spec.js`, so a CVE published after the last green run
  on main shipped signed and published — which is exactly what would have
  happened this month. It now runs both, Linux-only, before the build. A
  release blocked by a fresh upstream advisory is the intended outcome.
- The two steps that shell out to `apt-get` (`Project-specific clean check` and
  `Ensure race detector toolchain`) are bounded with `timeout-minutes: 5`. They
  normally take seconds; one stalled for close to an hour and had to be
  cancelled by hand, which without a bound would have run to the six-hour job
  default.
- **`update` on a current npm install no longer re-runs npm.** `runUpdate`
  routes npm-managed installs into `runNPMUpdate` before reaching the binary
  path's version comparison, and `runNPMUpdate` had no comparison of its own —
  so a bare `update` shelled out to `npm install -g ...@latest` every time,
  even when already on the latest version. CLI-SPEC §14 places the idempotent
  no-op check before any package-manager command precisely to avoid this: the
  needless install is slow and noisy at best, and at worst turns a guaranteed
  no-op into an error envelope when npm fails for an unrelated reason (registry
  auth, offline, EACCES). The npm path now performs the same check the binary
  path always did and returns the `noop` result. Both no-op payloads also carry
  `target_version` now, so `current_version == target_version` holds as §14
  requires. Covered by `TestUpdate_NPMDrive_NoOpDoesNotInstall`, which fails
  against the old code.
- **`update --target-version <older>` downgrades again instead of reporting a
  no-op.** Both update paths asked `compareVersions(current, resolved) >= 0`,
  which conflates "already on that version" with "running something newer".
  With no version requested the target is whatever `latest` resolves to and
  being ahead of it really is nothing to do; but `--target-version` names an
  exact version to install, so asking for an earlier one is a downgrade the
  caller meant. The binary path had always swallowed it this way; the npm path
  did not until the no-op check above was added to it. Both now share
  `updateIsNoOp`, which only treats an explicitly requested version as a no-op
  when it equals the running one.

## [1.0.11] - 2026-07-02

### Fixed

- **`npm ci` lockfile drift fixed.** The per-platform `optionalDependencies` subentries in `package-lock.json` (`node_modules/@fateforge/wechat-mp-cli-*`) were missing their `version`, so once those platform packages were published, `npm ci` failed its consistency check (`lock file's <pkg>@ does not satisfy <pkg>@<version>`). The version bump (`scripts/version-files.js`) now syncs the lockfile platform subentries too, and `check-version.js` guards them, so the drift can't silently recur.

## [1.0.10] - 2026-06-29

### Fixed

- `update` Sigstore signature verification now bounds the TUF trust-root refresh with a timeout and binds it to the command context. A hung or slow Sigstore TUF registry can no longer stall the `verify_signature` stage indefinitely, and a SIGINT during the refresh is honored instead of being swallowed until the fetch returns (CLI-SPEC §14).
- `update` now classifies a TUF trust-root **refresh** failure (network/timeout) as a retryable network condition (wrapped as a bundle-download failure) instead of the non-retryable `E_INTEGRITY` reserved for a genuine signature/identity/checksum mismatch.
- `update` notice cache reads are now version-aware: a cached `update_available` notice is suppressed once the running binary is already at or past the cached latest version. Business commands no longer keep advertising an update to a version that is already installed for up to the 24h cache TTL (for example, right after a successful update).

## [1.0.9] - 2026-06-25

### Added

- **Contract single-source**: vendors `ai-native-cli-spec@v1.4` into `.agent/` (specs, `contract/contract.json`, codegen scripts). `internal/contract/contract_gen.go` is now generated from `contract.json` and is the binding source for every error-code → exit-code → retryability mapping. `scripts/check-spec.js` is the CI-red guard against drift.
- `ExitCodeForErrorCode(code)` and `RetryableForErrorCode(code)` functions in `internal/output`, both delegating to `internal/contract` so the output layer cannot drift from the fleet contract (CLI-SPEC §6).
- **Contract conformance test** (`internal/output/contract_conformance_test.go`): asserts every emitted error code is in `contract.Codes` with exact exit+retryable, `SchemaVersion` matches, and envelope top-level/meta keys are within the canonical sets — including catching any stray `meta.timestamp`.
- **npm-drive update**: `update` now detects npm installs (binary under `node_modules`) and, for those installs, **executes `npm install -g @fateforge/wechat-mp-cli@<ver>`** on the user's behalf via the testable seam `updateRunPackageManager` instead of self-replacing the npm-managed binary. `--dry-run` previews the command without executing. A PM failure emits `E_IO` (exit 1, `binary_replaced:false`). Standalone GitHub binaries keep the Sigstore self-update path.

### Changed

- `meta.timestamp` removed from the JSON envelope: the canonical contract (`meta_required_keys: [duration_ms]`, `meta_optional_keys: [notices]`) does not include `timestamp`, so it was a conformance violation caught by the new conformance test.
- `.agent/` specs synced from `ai-native-cli-spec@v1.4` (single-source replaces hand-maintained copies).
- `SchemaVersion` in `internal/output` now references `contract.SchemaVersion` (was a hard-coded string literal).
- CI: `Verify spec/contract sync` step added to `npm-audit` job, immediately after `Verify version sync`.

## [1.0.8] - 2026-06-25

### Changed

- Binary self-update on **Windows** now uses the same in-process atomic **rename trick** as Unix (write `.<name>.new` → move the in-use binary aside to `.<name>.old` → rename `.new` into place → roll back from `.old` on failure). The old `.cmd` replace-on-restart helper script is gone: `update` completes the swap in one call and reports `status: "updated"` / `binary_replaced: true` on every platform — no `scheduled` state, no restart required.

### Fixed

- `update` failure classification no longer collapses every fault into one class (CLI-SPEC §6/§14). A **discover/download** HTTP failure is now mapped by upstream status — `404` → `E_NOT_FOUND` (exit 3, non-retryable; e.g. an unknown `--target-version`), `429` → `E_RATE_LIMITED`, `5xx` → `E_SERVER`, timeouts → `E_TIMEOUT` (exit 8) — instead of always reporting `E_NETWORK`. Failing to **download the signature bundle** is now a retryable network failure at the `download` stage rather than a non-retryable `E_INTEGRITY` verdict; only an actual signature/identity/checksum verification failure (or a release that ships no bundle at all) stays `E_INTEGRITY` (exit 1, non-retryable). A SIGINT during the verify stage still unwinds to the terminal `E_INTERRUPTED` (exit 130) envelope.
- `update --check` (and the `doctor` / cached update notices) now report the **real `install_method`** instead of a hardcoded `github-binary`: a binary running from an npm `node_modules` tree reports `npm` and carries a `manager_command` (`npm install -g @fateforge/wechat-mp-cli@latest`), and an explicit `WECHAT_MP_CLI_INSTALL_METHOD` override wins. This stops an agent from being told to self-update a binary its package manager owns.

## [1.0.7] - 2026-06-22

### Added

- The update-available notice now also rides along on **every command's `meta.notices`** (CLI-SPEC §3/§14), read **only from the local cache** with zero network I/O. The cache is refreshed by the active-check commands (`update --check`, and a best-effort short-timeout check in `doctor`); business commands surface the cached notice without phoning home. `meta.notices` is omitted when the cache has nothing to report (or its entry is past TTL).
- Update-notice **severity grading**: severity is computed at check time from the embedded CHANGELOG delta between the running version and the latest and stored in the cache. It is `warning` when the delta contains a `security` entry OR the latest crosses a major version, otherwise `info` (`critical` is reserved and not emitted). The graded notice appears both in the active-check command `data.notices` and, read-only from cache, in any command's `meta.notices`.

## [1.0.6] - 2026-06-21

### Changed

- `update` is now a **single command with no confirm token**: a bare `wechat-mp-cli update` performs the whole self-update in one call (resolve latest or `--target-version` → verify signature → verify checksum → replace binary → sync Skill). Self-update is exempt from the `--dry-run` → `--confirm <token>` write gate; the safety guarantee is the in-process Sigstore verification, not an agent's review of a preview. `--check` and `--dry-run` remain optional read-only flags, and `--dry-run` no longer issues a `confirm_token` / `expires_at`. `update` is idempotent: already-latest returns `ok` with a no-op result. (Other data-write commands keep their dry-run → confirm flow unchanged.)

### Added

- Staged update failure & interruption envelope: every `update` failure carries `stage` (`discover|download|verify_signature|verify_checksum|replace|skill_sync`), `current_version`, `binary_replaced`, and `skill_sync_status` so an agent always knows its post-failure state. A SIGINT/SIGTERM during `update` still emits a terminal JSON envelope (`E_INTERRUPTED`, exit 130), cleans the temp dir, and states the true post-state.
- Error codes `E_IO` (exit 1) and `E_INTERRUPTED` (exit 130).

### Fixed

- `update` replace-stage local failures (temp dir, extract, file write/rename, disk) now classify as `E_IO` (exit 1), and permission failures as `E_FORBIDDEN` (exit 4), instead of being misreported as a retryable `E_NETWORK`. A Skill-sync failure *after* a successful binary swap is now reported as **partial success** (`ok:false`, `binary_replaced:true`, retryable, with `skill_sync_command`) instead of a hard `E_NETWORK` that lost the fact the binary already updated. Integrity failures remain non-retryable `E_INTEGRITY` (unchanged).

## [1.0.5] - 2026-06-16

### Fixed

- npm `optionalDependencies` platform-package pins now match the package version. The previous release bumped the top-level version but left the pins at the prior version, so `npm install` resolved a stale platform binary (the new wrapper with the old binary). The publish workflow now rewrites `optionalDependencies` from the package version before `npm publish`, so the pins can no longer drift from the single source of truth.

## [1.0.4] - 2026-06-16

### Changed

- `update` is rewritten from package-manager delegation (npm/go install) to a self-contained verified binary self-update: download the release archive + `checksums.txt` + Sigstore bundle, verify the signature **in-process** (embedded `sigstore-go`, embedded TUF root) against this repo's tagged release-workflow identity, verify the archive SHA256, and replace the running binary — no dependency on npm/go/pip being installed. Releases are signed with `cosign sign-blob --new-bundle-format`.

### Security

- Verification is mandatory and fail-closed (no skip path); release-integrity failures return the non-retryable `E_INTEGRITY` code (exit 1) instead of a retryable network code.

## [1.0.3] - 2026-06-15

### Added

- Batch operations (CLI-SPEC §15): `message mass sendall`/`send`/`preview`/`get`/`delete` broadcast a message to all followers, a tag, or an explicit openid list (≤10000, one async job) — all gated by `--dry-run` → `--confirm` plus `--dangerous` for the critical/high writes; poll delivery with `message mass get --msg-id`. `user info-batch --openids` fetches up to 100 follower profiles per call, auto-chunking longer lists, and returns one aggregated `items[]` (keyed by openid `target`) plus a `summary{total,succeeded,failed}` so a per-item failure never fails the whole command (`--continue-on-error`, default `true`).

### Changed

- npm scope 迁移 `@fatecannotbealtered-` → `@fateforge`（无横线 org 在 npm 被占，迁移到 `@fateforge`）。主包与各平台包（`@fateforge/wechat-mp-cli-<os>-<arch>`）一并改名；GitHub org / go module path（`github.com/fatecannotbealtered/...`）与 release 源保持不变。

### Fixed

- `message mass sendall`: enforce `--to-all` and `--tag-id` as mutually exclusive. Previously giving both let `--to-all` silently win; now the audience guard requires exactly one and returns `E_VALIDATION` when both are set.

## [1.0.2] - 2026-06-14

### Added

- `qrcode create` (ticket + showqrcode URL); `user info` / `user list`; `tag` CRUD + `tag members` + batch `tag tagging`/`untagging`; `menu addconditional` (personalized menus).
- `reference` now exposes a real per-command `output_schema` + `examples[]`, guarded against regression.

### Changed

- Confirm tokens are now single-use (E_CONFLICT on replay) for write commands.

## [1.0.1] - 2026-06-14

### Added

- Expanded WeChat `errcode` mapping so agents get an accurate `error.code` + `retryable`: `40164` (IP not in allowlist) → `E_FORBIDDEN` with an actionable hint pointing at `remote ssh-command` / `setup proxy set` (the recovery path the proxy feature exists for); `42001` (access_token expired) → `E_AUTH` retryable; `40007`/`41030` (bad media_id / invalid menu) → `E_NOT_FOUND`.

### Fixed

- `changelog` now reads CHANGELOG.md embedded into the binary (`go:embed`), so it returns real content regardless of the working directory the agent runs the binary from; previously it read `./CHANGELOG.md` from the CWD and fell back to a stub everywhere else.

## [1.0.0] - 2026-06-14

First stable release: recorded live smoke against the real WeChat Official Account API (`docs/LIVE-SMOKE-EVIDENCE.md`); `release_readiness` is `stable` with `live_smoke_status: verified`.

### Added

- Recorded live smoke against the real WeChat API (2026-06-14): `stable_token` lifecycle, asset/draft/menu reads, the `--dangerous` T2 write gate, and a real temporary-material upload through the dry-run/confirm chain.
- Initial Go implementation for the AI-native WeChat Official Account CLI.
- Self-description commands: `context`, `doctor`, `reference`, `changelog`, and `update --check`.
- Local account configuration with encrypted AppSecret storage and environment variable overrides.
- HMAC-backed `--dry-run` to `--confirm <confirm_token>` flow for write commands.
- WeChat API client for token refresh, image upload, draft add/batchget/get/delete, publish submit, and publish status.
- Goldmark GFM Markdown renderer with frontmatter metadata support.
- Local image inspection, conversion, and compression before WeChat uploads.
- Automatic local inline image upload and `<img src>` replacement during draft creation.
- Draft update and draft count commands.
- Published article lifecycle commands: list, get article, and delete.
- Comment management commands: open, close, list, mark/unmark featured, delete, reply add, and reply delete.
- Article and user analytics commands backed by WeChat datacube endpoints.
- Published-content analytics commands for WeChat's `getarticleread`, `getarticleshare`, `getbizsummary`, and `getarticletotaldetail` endpoints.
- API proxy support through `WECHAT_MP_CLI_API_PROXY` and `setup proxy`.
- `remote ssh-command` helper for SSH SOCKS egress through an allowlisted server.
- Permanent material commands: `asset count/list/get/delete`.
- Temporary media commands: `asset temp upload/get/get-hd-voice`.
- Draft/publish switch commands: `draft switch status/enable`.
- Custom menu commands: `menu get/set/delete`.
- Webhook verification command: `webhook verify`.
- Official endpoint coverage documentation under `docs/`.
- MVP command groups: `setup account`, `setup proxy`, `remote`, `token`, `render`, `image`, `asset`, `draft`, `publish`, `menu`, and `webhook`.
- Package-level tests for confirmation tokens, config loading, rendering, API client behavior, and reference metadata.

### Changed

### Fixed

### Deprecated

### Removed

### Security

- Write commands require operation-bound confirmation tokens.
- Token refresh output redacts access token values by default.
- Public publication, material deletion, menu changes, credential changes, and proxy changes are modeled as confirmed writes.

<!--
Copy the block below for each release. Newest version first.
Keep the link references at the bottom of the file in sync.

## [0.1.0] - 2026-06-12

### Added

- Access tokens now come from `/cgi-bin/stable_token` (does not invalidate tokens held by other services on the same AppID) and are cached encrypted in `~/.wechat-mp-cli/token-cache.json`, reused until a 5-minute expiry margin; `token status` reads the cache without minting, `token refresh` forces a new token, and `context`/`doctor` report token validity and expiry (CLI-SPEC §15.1).
- App secrets now live in the OS keyring per app_id (SEC-SPEC §4 keyring three-part pattern); `config.json` keeps zero secrets with a `secret_storage` marker, machine-bound AES file encryption remains as the visible fallback, and account removal clears the keyring entry and cached token.
- T2 second gate: high/critical risk writes (publish submit/delete, draft create/update/delete, menu set/delete, asset delete, comment open/close/delete/reply-add, draft switch enable) require `--dangerous` in both the dry-run and confirm steps (SEC-SPEC §3).
- External WeChat content (comment threads, draft and published article bodies, asset items) is tagged `_untrusted` (SEC-SPEC §2).
- Redacted audit logging for write commands under `~/.wechat-mp-cli/audit/` (monthly JSONL, 3-month retention, `--quiet` cannot disable it; opt out with `WECHAT_MP_CLI_NO_AUDIT=1`).
- `reference` exposes `release_readiness` (beta: FCC verified via the enumeration guard, live smoke evidence missing) and `doctor` reports the matching check plus a `credentials` lifecycle check.
- FCC enumeration guard (`TestFCC_EveryLeafCommandHasTest`) and a boundary test suite (`test/e2e`) driving all 64 leaf commands through the real binary against a mock WeChat upstream, including the dry-run→confirm cycle, dangerous-gate, `_untrusted`, and token-cache contract tests.
- First public release.

### Changed

### Fixed

### Deprecated

### Removed

### Security

[Unreleased]: https://github.com/fatecannotbealtered/wechat-mp-cli/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/fatecannotbealtered/wechat-mp-cli/releases/tag/v0.1.0
-->

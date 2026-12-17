# Live Smoke Evidence

Recorded live smoke for `release_readiness.required_evidence:
recorded_live_smoke_for_stable`, run against the **real WeChat Official
Account API** (`https://api.weixin.qq.com`).

- **Date:** 2026-06-14
- **Target:** a WeChat Official Account **sandbox/test account** (测试号).
  The AppID and AppSecret are intentionally **not** recorded here; only
  aggregate pass/fail. Credentials were supplied via the
  `WECHAT_MP_CLI_APP_ID` / `WECHAT_MP_CLI_APP_SECRET` environment variables.
- **Method:** each command invoked with `--format json`; envelope `ok`/`error`
  asserted. The one real write was a temporary material upload, which WeChat
  auto-expires in 3 days — no cleanup required.

## Guided sign-in and IP-allowlist diagnostics — mock-verified, live pending

New surface: `auth login` / `auth list` / `auth status` / `auth switch` /
`auth logout`, `doctor --network`, and the per-account proxy override.

**No live run was performed for this round.** The sign-in flow needs a real
AppID/AppSecret pair and a real 40164 rejection to exercise, and the issue
that tracks this work assigns the real-account acceptance to the owner (a
Mac session with real credentials) — it was explicitly out of scope for the
implementing agent, which is forbidden from touching real credentials.

Verification was therefore done **offline against the built binary** and
against a **mock upstream**, with synthetic credentials only. Aggregate
pass/fail only — no AppID, AppSecret, token, or source IP is recorded here.

| Contract point | Result | Method |
|---|---|---|
| `auth login` — non-interactive, no prompt, no browser | PASS | e2e `TestAuthLoginWithoutATerminalNeverPrompts`: no terminal ⇒ no prompt, no browser, `E_CONFIRMATION_REQUIRED` naming `--dry-run`/`--alias`; `TestAuthLoginWithoutCredentialsIsAUsageError`: missing flags ⇒ `E_USAGE`, exit 2. |
| `auth login` — fresh token request, not the cached one | PASS | cmd unit test `TestVerifyCredentialUsesAFreshToken`: exactly one upstream request, the cached token is never read. |
| `auth login` — credential verified, then saved by `--confirm` | PASS | e2e `TestAuthLoginVerifiesAndSaves`: dry-run returns a confirm token, the confirm step persists the credential, the roster shows it, and the AppSecret appears in neither stdout nor stderr. |
| 40164 — valid observed IP | PASS | e2e `TestAuthLoginReportsTheObservedIPOn40164`: `E_FORBIDDEN`, exit 4, `details.observed_source_ip` = the address WeChat named, `details.console_url` + `details.remediation` present, not retryable. |
| 40164 — missing IP | PASS | cmd unit test `TestParseObservedIP/missing_address`: no address is reported. |
| 40164 — malformed IP | PASS | e2e `TestAuthLoginReportsNoIPWhenWeChatDoesNotNameOne`: `observed_source_ip` is null with an explanatory note — a malformed address is never forwarded to the user. |
| 40164 — retry after the allowlist update, and a changed IP | PASS | cmd unit tests `TestVerifyCredentialRetriesAfterTheAllowlistUpdate` and `TestVerifyCredentialReportsAChangedObservedIP`: the flow retries and reports the new address ("changed from … to …"). |
| 40164 — cancel | PASS | cmd unit test `TestVerifyCredentialCancelsCleanly`: a closed input ⇒ `E_INTERRUPTED`, nothing saved. |
| Existing-account preservation on failure | PASS | e2e `TestAuthLoginReportsTheObservedIPOn40164`: the previous credential of the alias survives the failed sign-in. |
| Invalid credentials | PASS | e2e `TestAuthLoginReportsInvalidCredentials`: `E_AUTH`, exit 4. |
| Timeout | PASS | e2e `TestAuthLoginTimesOut`: `E_TIMEOUT`, exit 8, retryable. |
| Secret redaction | PASS | e2e + cmd unit tests: the AppSecret never appears in stdout, stderr, the dry-run preview, the error envelope, the audit log, or the confirm-token payload; the pending record stores it machine-bound encrypted. |
| Same proxy path as business calls | PASS | e2e `TestAuthLoginUsesTheSameProxyPath`: the verification request goes through the configured proxy; cmd unit test `TestProxyForPrefersTheAccountOverride`: a per-account override wins over the global proxy. |
| `doctor --network` | PASS | e2e `TestDoctorNetworkReportsTheAllowlistState` / `TestDoctorNetworkReportsNotBlockedWhenTheAPIAnswers` / `TestDoctorNetworkReportsUnknownWithoutCredentials` / `TestDoctorNetworkProvesTheAllowlistWithCredentials` / `TestDoctorNetworkSeparatesThePublicLookup`: blocked vs reachable, the observed address, the console URL, the remediation, the optional public-address lookup reported separately, and the graded verdict (`unknown` without credentials, `allowed` only from a credentialed request). |
| Secret redaction — proxy password | PASS | e2e `TestAccountRosterNeverPrintsTheProxyPassword` + config unit test `TestPublicAccountsNeverCarriesTheProxyPassword`: a proxy URL of the form `http://user:password@host` never reaches stdout, not in the roster, not in the dry-run preview, not in `context`. |
| Secret redaction — staged access token | PASS | config unit test `TestPendingLoginKeepsTheAccessTokenEncrypted`: `pending-login.json` carries the verification token encrypted (`access_token_enc`), never in clear text. |
| Secret at rest — proxy password | PASS | config unit tests `TestProxyPasswordIsEncryptedAtRest` / `TestProxyWithoutAPasswordIsStoredAsIs` / `TestSaveMigratesALegacyPlaintextProxy` / `TestPendingLoginKeepsTheProxyPasswordEncrypted` + e2e `TestConfigOnDiskHoldsNoSecret`: the password is stored encrypted next to the URL (`proxy_password_enc`), the scheme, host, port and username stay readable, a proxy without a password is stored as it is, and a legacy plaintext entry keeps working until the next save migrates it. |
| Secret storage backend switch | PASS | config unit tests `TestSecretStorageModeIsReadFromTheEnvironment` / `TestEncryptedFileModeNeverTouchesTheKeyring` / `TestEncryptedFileModeDoesNotBlockOnAnUnresponsiveKeyring` / `TestKeyringModeRequiresTheKeyring` + e2e `TestConfigOnDiskHoldsNoSecret`: `WECHAT_MP_CLI_SECRET_STORAGE=encrypted-file` keeps the OS keyring out of the picture entirely — the macOS keychain backend shells out to `/usr/bin/security` and blocks forever when HOME has no login keychain — while `keyring` turns a keyring refusal into an error instead of a silent fallback. |
| Secret redaction — proxy password in the audit trail and in errors | PASS | audit unit test `TestSanitizeArgsRedactsProxyPasswords` + mpapi unit test `TestNewWithProxyRedactsThePasswordInAnInvalidURL`: the proxy URL is recorded in its redacted form in the audit log, and the URL parser's error no longer quotes the raw URL. |
| Doctor verdict — no stale error | PASS | cmd unit test `TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess` + e2e `TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess`: a successful credentialed probe clears the `errcode`/`errmsg` of the preceding credential-free probe, so a passed verdict never carries an error code. |
| Doctor verdict — one account's credential is not credited to another app_id | PASS | cmd unit test `TestDoctorNetworkDoesNotCreditAnotherAccountsCredential` (the account's proxy records the requests: no credentialed request for the other app_id) + e2e `TestDoctorNetworkDoesNotCreditAnotherAccountsCredential` + positive control `TestDoctorNetworkStillVerifiesTheAccountWithItsOwnAppID`: with an `--app-id` that is not the account's own, the credentialed probe is skipped and the verdict rests on the AppID probe alone. |
| Shared secret of one app_id survives another alias's sign-out | PASS | config unit tests `TestSaveKeepsTheSharedSecretWhenAnotherAliasHoldsIt` / `TestSignInKeepsTheSharedSecretOfAnotherAlias` / `TestLogoutKeepsTheSharedSecretOfAnotherAlias` / `TestRemoveKeepsTheSharedSecretOfAnotherAlias` (both roster orders) + the controls `TestLogoutDropsTheSecretWhenNoAliasHoldsIt` / `TestRemoveDropsTheSecretWhenNoAliasHoldsIt`: the stored secret is keyed by app_id and shared by every alias of that account, so it is dropped only when no alias holds it any more. |
| State lock — a live holder keeps it | PASS | config cross-process test `TestLockIsNotTakenFromALiveHolder` (a helper process holds the lock for 7s, longer than a waiter's whole budget): the competing writer times out and the holder's marker is left untouched. Fails on the previous implementation with "the lock was taken from a live holder". |
| State lock — a crashed holder is recovered | PASS | config cross-process test `TestLockIsRecoveredAfterACrashedHolder` (the helper dies without releasing): the abandoned marker is broken once it goes stale and the next writer proceeds. |
| State lock — competing writers serialize | PASS | config cross-process test `TestLockSerializesCompetingWriters` (four helper processes): the critical sections never overlap. |
| State lock — an owner never removes somebody else's lock | PASS | config cross-process test `TestReleaseDoesNotRemoveAnotherOwnersLock`: the marker is replaced by another owner while the holder is inside its critical section, and the holder's exit leaves the new owner's lock in place. Fails on the previous implementation. |
| Token lifetime | PASS | cmd unit tests `TestConfirmCachesTheTokenWithItsOriginalDeadline` / `TestConfirmDoesNotCacheAnExpiredToken` / `TestConfirmIgnoresATokenWithoutADeadline` + config unit test `TestPendingLoginKeepsTheAbsoluteTokenExpiry`: confirming later never extends the token beyond the deadline WeChat granted. |
| Browser-open failure, clipboard offer | PASS | cmd unit tests `TestGuideConsoleFallsBackWhenTheBrowserCannotOpen` / `TestGuideConsoleNeverOpensWithoutConsent` / `TestGuideConsoleSkipsTheBrowserWhenDisabled`: the browser is never opened without an explicit yes, and a failure only prints the URL. |
| Concurrent writes | PASS | config unit test `TestConcurrentSavesKeepEveryAccount` (race detector): the load/mutate/save cycle is serialized, so no account is dropped. |

**Live acceptance is still owed** for the guided sign-in on a real account
(the successful path, and the manual allowlist update followed by a successful
retry). Until that is recorded here, the sign-in surface should be read as
mock-verified only — the same honest classification the batch round below
carries.

## 2026-06-14 — v1.0.2 new commands (live)

Verified against the same test account (aggregate only):

| Command | Result | Notes |
|---|---|---|
| `qrcode create --scene-str … --expire-seconds 60` (dry-run → confirm) | PASS | returned ticket + `showqrcode_url` |
| `tag create` / `tag get` / `tag update` / `tag delete` (dry-run → confirm) | PASS | full CRUD; created tag id 100, updated, then deleted (cleaned up) |
| `user list` | PASS | `total: 0`, `next_openid: ""` — correct empty result (test account has no followers) |
| `menu addconditional --file … --dangerous` (dry-run) | PASS | preview generated; not confirmed to avoid leaving persistent conditional-menu state |
| `user info <openid>` · `tag members` · `tag tagging`/`untagging` | implemented, mock-verified | **not live-exercisable on the test account** — these need real followers, which the 测试号 has none of. The commands authenticate and call the real endpoints correctly; only follower data is unavailable in the sandbox. |

All v1.0.2 new commands are implemented + mock-verified; the follower-dependent ones are honestly noted as not exercisable on an empty test account.

## 2026-06-15 — batch commands (dry-run / contract only)

New batch surface: `message mass sendall` / `mass send --openids` / `mass preview`
/ `mass get` / `mass delete`, and `user info-batch`.

**Environment for this round: no live WeChat credentials were available**
(`doctor` → `account_config: warn (no account configured)`, no
`WECHAT_MP_CLI_APP_ID`/`_APP_SECRET`), and per the safety policy
broadcast/irreversible batches are **dry-run only at night** regardless. So no
real broadcast, preview-send, recall, or follower read was executed against the
live API. Verification was done **offline against the built binary** (validation
/ gate / envelope / single-use confirm) plus the **mock-upstream e2e suite**
(per-item aggregation, replay-conflict through a real send to the mock).
Aggregate pass/fail only — no openids, msg_ids, tokens, or secrets recorded.

| Command | Result | Method |
|---|---|---|
| `message mass sendall` | dry-run only | binary: critical `--dangerous` double-gate enforced; `--dry-run` issues a confirm token (not executed); audience guard (`--to-all` xor positive `--tag-id`) and body guard (exactly one of `--text`/`--mpnews-media-id`) both return `E_VALIDATION`. **Not real-machine executed** (no creds + night policy). |
| `message mass send --openids` | dry-run only | binary: critical gate enforced; plural `--openids` (comma + repeated) de-duped, input order preserved, blast-radius `total`/`targets` shown in preview; empty list and dual-body → `E_VALIDATION`. **Not real-machine executed.** |
| `message mass preview` | dry-run only | binary: high-risk gate enforced; `--dry-run` confirm token issued; missing recipient (`--openid`/`--towxname`) → `E_VALIDATION`. Sends one real message when confirmed, so **not executed** (no creds). |
| `message mass delete` | dry-run only | binary: critical gate enforced; `--dry-run` token issued (not executed); `--msg-id ≤ 0` → `E_VALIDATION`. Irreversible recall → **dry-run only, never real-machine executed.** |
| `message mass get` | not tested (live) | binary: `--msg-id ≤ 0` → `E_VALIDATION` before any call; valid id with no creds → `E_CONFIG` (validation precedence confirmed). Live read **not tested** — needs a real `msg_id` + credentials. Read path mock-verified. |
| `user info-batch` | dry/structure only | binary: empty `--openids` → `E_VALIDATION`; populated list with no creds → `E_CONFIG` (validation + plural parse precede the call). Per-item aggregation (`items[]` keyed by openid, de-dupe, `_untrusted`, `summary` total/succeeded/failed) **mock-verified** in e2e. Live read **not tested** — needs real followers. |

### Contract points exercised this round

| Contract point | Result | Method |
|---|---|---|
| Single-use confirm token (replay rejected) | PASS | binary: dry-run → first `--confirm` consumes token (then `E_CONFIG`, no creds) → replay returns `E_CONFLICT` "token already used". Also mock e2e `TestBatch_MassSendConfirmThenReplayConflict`. |
| `--dangerous` second gate (high/critical) | PASS | binary: every critical (`sendall`/`send`/`delete`) and high (`preview`) command blocks with `E_CONFIRMATION_REQUIRED` when `--dangerous` is absent. |
| Partial-failure aggregation shape | PASS | mock e2e `TestBatch_InfoBatchAggregatesPerItem`: 3 inputs incl. one non-follower → `succeeded:2 / failed:1`, item order preserved, ghost item carries `E_NOT_FOUND`. |

No real broadcast, recall, preview-send, or follower read was performed. The
irreversible/broadcast batches (`mass sendall`, `mass send`, `mass delete`) were
**dry-run verified, never real-machine executed**, per the safety policy.

## 2026-06-15 — batch commands (real credentials, live probe)

Re-run of the batch surface **with real test-account credentials present** this
time (supplied via `WECHAT_MP_CLI_APP_ID` / `WECHAT_MP_CLI_APP_SECRET` env vars
only — never written to any file, commit, or this document). Built from branch
`smoke/batch-2026-06-15` source (`go build`); the globally installed v1.0.2 has
no batch commands.

- **Account state:** `user list` → `total: 0`, `next_openid: ""`. The test
  account still has **zero followers**, so follower-dependent reads have no live
  data and broadcasts have no recipients (non-polluting by construction).
- **AppID/AppSecret are intentionally not recorded.** Only aggregate pass/fail,
  WeChat return codes, and exit codes — no openids, msg_ids, tokens, or secrets.

### Live API probe results (real round-trips)

Each command was driven to a **real** `api.weixin.qq.com` call to observe the
genuine upstream return code per the test account's permission grant.

| Command | Classification | Live result |
|---|---|---|
| `user info-batch --openids` | **live** | Real batchget call; invalid openids → upstream `40003` mapped per-item to `E_VALIDATION`; `items[]`/`summary` aggregated correctly (see below). |
| `message mass sendall --to-all` | **live, permission OK** | Real call returned `errcode:0` "send job submission success" + a sandbox `msg_id`. Test account **has** sendall permission; 0 followers → no recipients reached. |
| `message mass send --openids` | **live, permission restricted (48001)** | Real call returned WeChat `48001 api unauthorized` → `E_FORBIDDEN`, exit 4. **Openid-list mass send is not authorized on the test account.** |
| `message mass preview` | **live, permission OK** | Real call returned `40003 invalid openid` (not 48001) → `E_VALIDATION`. The API accepted the request and only rejected the synthetic openid; preview permission is present. |
| `message mass get --msg-id` | **live** | Real call with a bogus id returned `40059 invalid msg id` → `E_VALIDATION`. Read permission present. |
| `message mass delete --msg-id` | **live** | Real call with a bogus id returned `40059 invalid msg id` → `E_VALIDATION`. Delete reached real API; only the bogus id was rejected. No real message recalled. |

**Permission summary:** on this test account only the **openid-list `mass send`**
returned `48001 api unauthorized`. `sendall`, `preview`, `get`, and `delete` all
reached genuine API behavior (`errcode:0` or content-level errors), so they are
**not** permission-restricted here.

### user info-batch aggregation (live)

Input `--openids o_fake_BBB,o_fake_AAA,o_fake_BBB --openids o_fake_AAA,o_fake_CCC`
resolved to exactly `[BBB, AAA, CCC]` — **de-duplicated, input order preserved**.
All three failed at the live batchget call (`40003`); the chunk-level error
mapped onto **every item** as `E_VALIDATION`, `summary{total:3,succeeded:0,failed:3}`
(counts equal the item tally), and the envelope carried `_untrusted:["items"]`.
**Success path (live, 2026-06-15 — owner scanned the test-account QR to follow):**
one real follower openid → `summary{total:1,succeeded:1,failed:0}`, `item.ok=true`
with the full subscriber profile (nickname / openid / subscribe_time / tagid_list /
remark / sex / … 17 fields) and `_untrusted` present. De-dupe + partial-failure in one
call: real openid ×2 + one bogus → `total:2` (folded), `succeeded:1/failed:1`, per-item
`[true,false]`. (No real openid/nickname values are recorded in this document.) The
`E_NOT_FOUND` ghost-item path remains mock-verified.

### Guards & gating (real creds present, so gates run for real)

| Contract point | Result | Method |
|---|---|---|
| `--dangerous` second gate (critical `sendall`) | PASS | Without `--dangerous`: `E_CONFIRMATION_REQUIRED`, exit 5. With `--dangerous --dry-run`: confirm token + `expires_at` issued. |
| Single-use confirm replay | PASS | `send` confirm token consumed by first call (token burned **before** the write, so even the 48001 failure consumed it); replay → `E_CONFLICT`, exit 6. |
| Audience guard — neither `--to-all` nor `--tag-id` | PASS | `E_VALIDATION` "set --to-all or a positive --tag-id", exit 2. |
| Audience guard — `--to-all` **and** `--tag-id` together | **PASS (fixed 2026-06-15, commit f2dcbef)** | Now rejected: both set → `E_VALIDATION` "mutually exclusive: set exactly one", exit 2. Originally an observed gap (`--to-all` silently won); fixed via XOR validation + unit test `TestResolveSendAllFilterXOR`. |
| Body guard — no body | PASS | `E_VALIDATION` "a message body is required", exit 2. |
| Body guard — both `--text` and `--mpnews-media-id` | PASS | `E_VALIDATION` "set only one of …", exit 2. |
| `mass get` / `info-batch` validation precedence | PASS | `--msg-id 0` and empty `--openids` → `E_VALIDATION` before any API call. |
| Dry-run envelopes (all batch cmds) | PASS | `send`/`preview`/`delete`/`sendall` dry-run all emit `operation` + `preview` + `confirm_token` + `expires_at`; `send` preview shows de-duped `targets[]` + `total`. |

### Honest classification per command

| Command | Grade |
|---|---|
| `user info-batch` | **live** (validation + per-item aggregation + **success path** against a real follower, 2026-06-15) |
| `message mass sendall` | **live**, permission OK (0 followers → no recipients) |
| `message mass send` | **live**, **permission restricted (48001)** |
| `message mass preview` | **live**, permission OK (only synthetic openid rejected) |
| `message mass get` | **live** |
| `message mass delete` | **live** (real API reached; only bogus id rejected) |

One gap found this round: `mass sendall` does not reject `--to-all` + `--tag-id`
supplied together (see guards table). No test account pollution occurred.

## Result by class

### Auth + token — PASS
| Command | Result |
|---|---|
| `doctor` | PASS (config + account credentials OK) |
| `token refresh` (stable_token) | PASS — real access token, `expires_in: 7200` |
| `token status` | PASS |

### Reads — PASS
| Command | Result |
|---|---|
| `asset count` | PASS |
| `asset list --type image` | PASS |
| `draft count` | PASS |
| `draft list` | PASS |
| `menu get` | PASS |
| `draft switch status` | PASS |

`asset list` output carries `_untrusted` markers for WeChat-controlled fields.

### Write safety + real execution — PASS
| Step | Result |
|---|---|
| `menu delete` without `--confirm` | blocked (`E_CONFIRMATION_REQUIRED`) |
| `menu delete --dry-run` without `--dangerous` | blocked: "high risk and requires --dangerous in both steps" (T2 double gate) |
| `menu delete --dangerous --dry-run` | confirm token issued, **not executed** |
| `asset temp upload --type image --dangerous` (dry-run → confirm) | **real temporary material created** (media_id returned); auto-expires in 3 days |

### Error taxonomy — PASS
| Path | Result |
|---|---|
| `asset list --type <invalid>` | `E_VALIDATION` |
| any write without `--confirm` | `E_CONFIRMATION_REQUIRED` |

## Notes

- This run used the WeChat sandbox/test account; its token, material, draft,
  and menu endpoints are all live. A few advanced endpoints are restricted on
  test accounts, but the core token / asset / draft / menu surface — including
  the stable_token lifecycle and the T2 `--dangerous` write gate — is exercised
  end-to-end here.
- No defects were found in this run.

## Reproduce

```bash
export WECHAT_MP_CLI_APP_ID=<appid>
export WECHAT_MP_CLI_APP_SECRET=<secret>
wechat-mp-cli doctor --compact
wechat-mp-cli token refresh --compact
wechat-mp-cli asset count --compact
wechat-mp-cli asset temp upload --type image --dangerous cover.png --dry-run --compact
wechat-mp-cli asset temp upload --type image --dangerous cover.png --confirm <token> --compact
```

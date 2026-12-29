<h1 align="center">wechat-mp-cli</h1>

<p align="center">
  <strong>Agent-native WeChat Official Account CLI &middot; JSON-first &middot; dry-run guarded</strong>
</p>

<p align="center">
  <a href="README.md">English</a> &middot; <a href="README_zh.md">中文</a>
</p>

<p align="center">
  <a href="https://github.com/drtx32/wechat-mp-cli/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/drtx32/wechat-mp-cli/ci.yml?branch=main&style=for-the-badge&logo=githubactions&logoColor=white&label=CI"></a>
  <a href="https://goreportcard.com/report/github.com/fatecannotbealtered/wechat-mp-cli"><img alt="Go Report" src="https://img.shields.io/badge/Go%20Report-checked-00ADD8?style=for-the-badge&logo=go&logoColor=white"></a>
  <a href="https://www.npmjs.com/package/@fateforge/wechat-mp-cli"><img alt="Upstream npm" src="https://img.shields.io/npm/v/@fateforge/wechat-mp-cli?style=for-the-badge&logo=npm&logoColor=white&label=upstream%20npm&color=CB3837"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-7C3AED?style=for-the-badge"></a>
</p>

<p align="center">
  <img alt="Agent native" src="https://img.shields.io/badge/agent-native-111827?style=for-the-badge">
  <img alt="JSON first" src="https://img.shields.io/badge/output-JSON--first-0891B2?style=for-the-badge">
  <img alt="Dry-run guarded" src="https://img.shields.io/badge/writes-dry--run%20guarded-F59E0B?style=for-the-badge">
</p>

AI-native CLI for WeChat Official Account operations. The current milestone is API-first: account setup, token checks, image processing/upload, Markdown-to-draft creation, draft management, publish lifecycle, comments, article analytics, permanent and temporary materials, custom menus, remote API proxy helpers, and webhook verification.

## Why This Exists

Most WeChat Official Account workflows are browser-heavy and hard for agents to operate safely. `wechat-mp-cli` exposes the workflow as a deterministic CLI contract:

- JSON envelope output by default.
- `context`, `doctor`, and `reference` for live self-description.
- `--dry-run` to `--confirm <confirm_token>` for writes.
- Local encrypted AppSecret storage with environment variable override.
- Stable exit codes and `E_*` error codes for agent recovery.

Worst-case risk tier: **T2**. This tool can create drafts and submit public publication jobs with the configured WeChat credential.

## Install

This is a fork of [the upstream project](https://github.com/fatecannotbealtered/wechat-mp-cli), with independently maintained changes. **Use these instructions to install this fork.** The upstream npm package does not contain the fork's commits.

### macOS / Linux (one-step install)

Requires Git and Go 1.26.6+. The command fetches the fork's main branch into a temporary directory, installs the binary, and removes the temporary checkout.

```sh
sh -c 'set -eu; d=$(mktemp -d); trap "rm -rf -- \"$d\"" EXIT; git clone --depth 1 https://github.com/drtx32/wechat-mp-cli.git "$d"; cd "$d"; go install -ldflags "-X github.com/fatecannotbealtered/wechat-mp-cli/cmd.version=$(git rev-parse --short HEAD)" ./cmd/wechat-mp-cli'
wechat-mp-cli --version
```

Go installs to `$(go env GOPATH)/bin` by default, or to `GOBIN` when set. Add that directory to PATH if necessary. To update the fork, repeat the install command; account configuration is preserved.

### Windows (PowerShell)

Requires Git and Go.

```powershell
$d = Join-Path ([IO.Path]::GetTempPath()) ("wechat-mp-cli-" + [guid]::NewGuid())
git clone --depth 1 https://github.com/drtx32/wechat-mp-cli.git $d
if ($LASTEXITCODE -ne 0) { throw "Git clone failed" }
Push-Location $d
try {
    $rev = git rev-parse --short HEAD
    go install -ldflags "-X github.com/fatecannotbealtered/wechat-mp-cli/cmd.version=$rev" ./cmd/wechat-mp-cli
    if ($LASTEXITCODE -ne 0) { throw "Go install failed" }
} finally { Pop-Location; Remove-Item -Recurse -Force $d }
wechat-mp-cli --version
```

### Agent Skill (optional)

```sh
npx skills add drtx32/wechat-mp-cli -y -g
```

### Upstream distribution

`npm install -g @fateforge/wechat-mp-cli` installs the **upstream** distribution, not this fork. The built-in `wechat-mp-cli update` also points to upstream release and npm channels; do not use it to replace a fork binary. This fork does not yet have its own published npm package or release binaries.

For a persistent source checkout, see [Development](#development).

## Configuration

Config file: `~/.wechat-mp-cli/config.json`.

Environment variables take precedence:

| Variable | Purpose |
| --- | --- |
| `WECHAT_MP_CLI_ACCOUNT` | Account alias for env-provided credentials |
| `WECHAT_MP_CLI_APP_ID` | WeChat Official Account AppID |
| `WECHAT_MP_CLI_APP_SECRET` | WeChat Official Account AppSecret |
| `WECHAT_MP_CLI_API_BASE` | API base URL override, defaults to `https://api.weixin.qq.com` |
| `WECHAT_MP_CLI_API_PROXY` | Optional API proxy, for example `socks5://127.0.0.1:1080` |
| `WECHAT_MP_CLI_SECRET_STORAGE` | Where app secrets are stored: `keyring` (OS keyring required), `encrypted-file` (OS keyring never touched), unset = keyring first, encrypted file as fallback |

Add a saved account:

```bash
export WECHAT_SECRET=...
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --default --dry-run --compact
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --default --confirm <confirm_token> --compact
```

## Signing In

`wechat-mp-cli auth login` is the guided onboarding. It behaves like
`gh auth login`, but for a credential you copy out of the WeChat console —
WeChat has no OAuth or device-code flow, and the CLI does not pretend
otherwise.

```bash
wechat-mp-cli auth login --dry-run --compact     # guide + verify
wechat-mp-cli auth login --confirm <confirm_token> --compact   # save
```

In a terminal it walks through the console (我的业务与服务 → 公众号 → 基本配置),
asks for the AppID and the AppSecret (the secret input is hidden), verifies
them with a fresh token request over the same proxy the business commands use,
and stores the credential in the OS keyring. Without a terminal it never
prompts and never opens a browser — pass `--alias`, `--app-id` and
`--secret-env` instead:

```bash
export WECHAT_SECRET=...
wechat-mp-cli auth login --alias prod --app-id wx123 --secret-env WECHAT_SECRET --dry-run --compact
wechat-mp-cli auth login --alias prod --app-id wx123 --secret-env WECHAT_SECRET --confirm <confirm_token> --compact
```

Signing in never repoints the default account. Pass `--default` to promote the
account, or change it explicitly with `auth switch`.

The roster:

```bash
wechat-mp-cli auth list --compact            # configured accounts
wechat-mp-cli auth status --compact          # sign-in state of the default account
wechat-mp-cli auth status --all --compact    # sign-in state of every account
wechat-mp-cli auth switch --alias prod --dry-run --compact
wechat-mp-cli auth logout --alias prod --dry-run --compact
```

`auth logout` forgets the stored credential and the cached token; the alias
stays in the roster. Add `--purge` to drop the account entry as well.

## IP Allowlist Diagnostics

WeChat only serves requests from allowlisted addresses. When it rejects the
caller with error **40164**, the CLI reports the address **WeChat observed**
for that request (never a generic "what is my IP" lookup), tells you to add it
under 我的业务与服务 → 公众号 → IP 白名单 in the console, offers to copy it to
the clipboard, and retries once you confirm the update:

```
WeChat rejected the call because this IP is not in the API allowlist:
    203.0.113.45
```

The same information is available without signing in:

```bash
wechat-mp-cli doctor --network --compact
```

`doctor --network` reports `whitelist_state`, `observed_source_ip`,
`console_url` and the remediation. The optional `--public-ip` lookup is a
*different* question from the WeChat-observed address and is reported
separately, under `public_ip` — it is never a substitute for it.

The verdict is graded by the evidence behind it, and `whitelist_probe` names
that evidence:

| `whitelist_state` | meaning |
| --- | --- |
| `blocked` | WeChat returned 40164: the caller IP is not in that AppID's allowlist. `observed_source_ip` names the address to add. |
| `not_blocked` | A request that carried the AppID was *not* rejected by the allowlist; it failed later, usually on the credential. |
| `allowed` | A credentialed request succeeded: AppID, secret and caller IP were accepted together. |
| `unknown` | No conclusive evidence. A probe without an AppID makes WeChat evaluate no allowlist at all, so it can never prove that the allowlist passed. |

The probe is credential-free unless an account is configured. Pass
`--app-id wx123...` to judge one AppID's allowlist before the first sign-in;
the conclusive `allowed` verdict always needs a credentialed request, which
is what `auth login --dry-run` performs.

The credentialed probe only ever judges the account it belongs to: an
`--app-id` that is not the resolved account's AppID is probed **without** a
credential (the verdict then rests on the AppID probe alone, and the account's
own credential is never credited to another account).

When the caller IP is blocked on every request, route the traffic through an
allowlisted egress instead:

```bash
wechat-mp-cli remote ssh-command --host server.example.com --user deploy --local-port 1080 --compact
ssh -N -D 127.0.0.1:1080 deploy@server.example.com
wechat-mp-cli setup proxy set --url socks5://127.0.0.1:1080 --dry-run --compact
```

A per-account proxy keeps two accounts on separate egress paths:

```bash
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --proxy socks5://127.0.0.1:1080 --dry-run --compact
```

## Core Workflow

```bash
wechat-mp-cli context --compact
wechat-mp-cli doctor --compact
wechat-mp-cli reference --compact

wechat-mp-cli setup account test --account prod --compact
wechat-mp-cli token refresh --account prod --compact

wechat-mp-cli image upload cover.png --type material --account prod --dry-run --compact
wechat-mp-cli draft create --markdown article.md --account prod --dry-run --compact
wechat-mp-cli publish submit --media-id <draft_media_id> --account prod --dry-run --compact
wechat-mp-cli publish status --publish-id <publish_id> --account prod --compact
```

Writes must be repeated with the returned `confirm_token`. Tokens bind the operation, payload hash, expiry, and a machine-local HMAC secret.

Markdown frontmatter can supply draft metadata:

```yaml
---
title: Article title
author: Alice
summary: Short summary
cover: imgs/cover.png
sourceUrl: https://example.com/original
need_open_comment: 1
only_fans_can_comment: 0
---
```

Local inline images are uploaded to WeChat body-image storage and `<img src>` values are replaced with returned WeChat URLs after confirmation. The cover image can come from `--cover-media-id`, `--cover-file`, frontmatter `cover`, or the first local inline image.

For a single cover image, draft create and update accept optional `--pic-crop-235-1` and `--pic-crop-1-1`. Both take normalized `x1_y1_x2_y2` coordinates on the original cover image, not separate uploads. For a 3350×1000 image with a 2350×1000 panel on the left and a 1000×1000 panel on the right, use `0_0_0.701493_1` and `0.701493_0_1_1`.

### Recent business capabilities (unreleased)

The [endpoint coverage matrix](docs/OFFICIAL_ENDPOINT_COVERAGE.md#issue-2-coverage-and-verification) describes the upstream requirements for cover coordinates, permanent voice/video/thumbnail upload, opt-in image/audio MCP responses, bounded list traversal, message/interface analytics, and draft product-card lookup. Discover the options in the installed binary with `wechat-mp-cli reference`. These analytics do not read or reply to private messages.

```bash
wechat-mp-cli asset upload ./clip.mp4 --type video --title Demo --dry-run
wechat-mp-cli draft list --all --max-pages 5 --no-content
wechat-mp-cli asset get --media-id IMAGE_ID --mcp-image
wechat-mp-cli asset temp get --media-id VOICE_ID --mcp-audio
```

The MCP modes are mutually exclusive with `--output` and require JSON. Use `--output` for unsupported types or payloads over 4 MiB. With a CLI2MCP Gateway synthetic run tool, choose native MCP response mode; a normal tool must allow enough output for the encoded response. Never pass a native media response off as a standard CLI JSON envelope.

## Remote API Egress

If your local IP is not in the WeChat API allowlist, run an SSH SOCKS tunnel through an allowlisted server:

```bash
wechat-mp-cli remote ssh-command --host server.example.com --user deploy --local-port 1080 --compact
ssh -N -D 127.0.0.1:1080 deploy@server.example.com
wechat-mp-cli setup proxy set --url socks5://127.0.0.1:1080 --dry-run --compact
```

## Current Commands

| Area | Commands |
| --- | --- |
| Self-description | `context`, `doctor`, `doctor --network`, `reference`, `changelog`, `update --check` |
| Sign-in | `auth login/list/status/switch/logout` |
| Account setup | `setup account add/list/default/remove/test` |
| API proxy | `setup proxy status/set/clear`, `remote ssh-command` |
| Token | `token status/refresh` |
| Rendering | `render markdown/html` |
| Images | `image prepare/upload` |
| Materials | `asset count/list/get/delete`, `asset temp upload/get/get-hd-voice` |
| Drafts | `draft create/update/count/list/get/delete`, `draft switch status/enable` |
| Publish | `publish submit/status/list/get-article/delete` |
| Comments | `comment open/close/list/mark/unmark/delete/reply-add/reply-delete` |
| Analytics | `analytics article summary/total/read/read-hour/share/share-hour/published-read/published-share/published-summary/published-detail`, `analytics user summary/cumulate` |
| Menu | `menu get/set/delete/addconditional` |
| QR codes | `qrcode create` |
| Followers | `user info/list` |
| Follower tags | `tag get/create/update/delete/members/tagging/untagging` |
| Webhook | `webhook verify` |

Planned next: richer WeChat typography themes and browser fallback.

## Development

```bash
git clone https://github.com/drtx32/wechat-mp-cli.git
cd wechat-mp-cli
make fmt
make test
make build
npm install --package-lock-only --ignore-scripts
```

Runnable examples live in [examples/](examples/), including a frontmatter article and a custom menu JSON payload.

The quality bar follows `ai-native-cli-spec`: public behavior documented in README, Skill, `reference`, `context`, `doctor`, `changelog`, and `update` should have command-level or package-level tests.

## Links

- Agent entry: [AGENTS.md](AGENTS.md)
- Skill: [skills/wechat-mp-cli/SKILL.md](skills/wechat-mp-cli/SKILL.md)
- CLI contract: [.agent/CLI-SPEC.md](.agent/CLI-SPEC.md)
- Official endpoint coverage: [docs/OFFICIAL_ENDPOINT_COVERAGE.md](docs/OFFICIAL_ENDPOINT_COVERAGE.md)
- Security: [SECURITY.md](SECURITY.md)
- Changelog: [CHANGELOG.md](CHANGELOG.md)
- Notice: [NOTICE.md](NOTICE.md)
- License: [MIT](LICENSE)

### Create an ordered multi-article draft

`draft create --articles-json` accepts one inline JSON array of 2–8 articles (combined UTF-8 JSON limit 65,536 bytes). The first array item is the lead article. Each item provides `title`, `content` (complete inline HTML), `cover_media_id` (existing permanent cover), optional `author`, `digest`, `source_url` (HTTPS), `pic_crop_235_1` and `pic_crop_1_1`. Local file paths and local image uploads are not supported with this grouped input. Do not mix the manifest with single-article flags. The existing single article command is unchanged.

```sh
manifest='[{"title":"Supply and demand","content":"<p>Supply...</p>","cover_media_id":"COVER1","pic_crop_235_1":"0_0_1_1"},{"title":"Market update","content":"<p>Market...</p>","cover_media_id":"COVER2","pic_crop_1_1":"0_0_1_1"}]'
wechat-mp-cli draft create --articles-json "$manifest" --dangerous --dry-run
# After review, execute the SAME argument with the returned confirmation token.
wechat-mp-cli draft create --articles-json "$manifest" --dangerous --confirm '<preview-token>'
```

The command makes one draft/add request and reads back the returned draft ID to check exact article count, order, titles and cover IDs. `E_CREATE_UNVERIFIED` means an add was acknowledged but was not independently verified. Do not retry or create another draft automatically; reconcile the original ID and published status first. No publish operation is performed.

<h1 align="center">wechat-mp-cli</h1>

<p align="center">
  <strong>面向 AI Agent 的微信公众号 CLI &middot; JSON 优先 &middot; dry-run 防护</strong>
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

面向 AI Agent 的微信公众号 CLI。当前阶段走 API-first 路线：账号配置、token 检查、图片处理与上传、Markdown 创建草稿、草稿管理、发布生命周期、留言管理、图文统计、永久/临时素材、自定义菜单、远程 API 代理辅助和 webhook 验签。

## 为什么做

微信公众号后台偏浏览器操作，不适合 Agent 稳定调用。`wechat-mp-cli` 把常用发布流程收敛成可审计、可测试、可机器解析的 CLI 契约：

- 默认 JSON envelope 输出。
- 通过 `context`、`doctor`、`reference` 自描述能力。
- 写操作统一使用 `--dry-run` 到 `--confirm <confirm_token>`。
- AppSecret 本地加密保存，环境变量优先覆盖。
- 稳定 exit code 和 `E_*` 错误码，方便 Agent 判断重试、修参或请人介入。

最坏情况风险等级：**T2**。本工具可以用配置好的公众号凭据创建草稿，并提交公开发布任务。

## 安装

本仓库是 [原项目](https://github.com/fatecannotbealtered/wechat-mp-cli) 的 fork，包含独立维护的功能与修复。**要安装本仓库的版本，请使用下面的命令**。原作者发布的 npm 包不包含 fork 的提交。

### macOS / Linux（一次安装）

需要 Git 和 Go 1.26.6+。一次执行即可自动获取本仓库 main、编译到 Go 的 bin 目录并清理临时源码，无需手动克隆工作区。

```sh
sh -c 'set -eu; d=$(mktemp -d); trap "rm -rf -- \"$d\"" EXIT; git clone --depth 1 https://github.com/drtx32/wechat-mp-cli.git "$d"; cd "$d"; go install -ldflags "-X github.com/fatecannotbealtered/wechat-mp-cli/cmd.version=$(git rev-parse --short HEAD)" ./cmd/wechat-mp-cli'
wechat-mp-cli --version
```

Go 默认安装到 `$(go env GOPATH)/bin`，也可通过 `GOBIN` 指定。如果命令找不到，请将该目录加入 PATH。升级 fork 时重复安装命令；不会删除账号配置。

### Windows（PowerShell）

同样需要 Git 和 Go。Windows 使用下面的源码安装方式：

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

### Agent Skill（可选）

```sh
npx skills add drtx32/wechat-mp-cli -y -g
```

### 原作者的发行版

`npm install -g @fateforge/wechat-mp-cli` 安装的是**原作者的发行版**，不是此 fork。内置 `wechat-mp-cli update` 仍指向原作者的 release / npm 渠道，使用 fork 时不要运行它来替换本机二进制。当前 fork 尚未发布独立 npm 包或 release 二进制。

开发者请看下方[开发](#开发)章节。

## 配置

配置文件：`~/.wechat-mp-cli/config.json`。

环境变量优先级最高：

| 变量 | 用途 |
| --- | --- |
| `WECHAT_MP_CLI_ACCOUNT` | 环境变量凭据对应的账号别名 |
| `WECHAT_MP_CLI_APP_ID` | 微信公众号 AppID |
| `WECHAT_MP_CLI_APP_SECRET` | 微信公众号 AppSecret |
| `WECHAT_MP_CLI_API_BASE` | API Base 覆盖，默认 `https://api.weixin.qq.com` |
| `WECHAT_MP_CLI_API_PROXY` | 可选 API 代理，例如 `socks5://127.0.0.1:1080` |
| `WECHAT_MP_CLI_SECRET_STORAGE` | AppSecret 的存储后端：`keyring`（必须用系统钥匙串）、`encrypted-file`（完全不碰系统钥匙串）、不设置则优先钥匙串、加密文件兜底 |

保存账号：

```bash
export WECHAT_SECRET=...
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --default --dry-run --compact
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --default --confirm <confirm_token> --compact
```

## 登录认证

`wechat-mp-cli auth login` 是引导式登录，形态接近 `gh auth login`，但凭据需要从微信公众平台手动复制——微信没有 OAuth 或设备码流程，CLI 不会假装有。

```bash
wechat-mp-cli auth login --dry-run --compact     # 引导 + 校验
wechat-mp-cli auth login --confirm <confirm_token> --compact   # 保存
```

在终端里运行时，它会引导你走公众号后台（我的业务与服务 → 公众号 → 基本配置），询问 AppID 和 AppSecret（密钥输入不回显），用**全新的** token 请求在与业务命令相同的代理路径上校验凭据，并把凭据存进系统钥匙串。非终端环境（Agent / MCP / CI）不会提示、也不会自动打开浏览器，改用 `--alias`、`--app-id`、`--secret-env` 传入：

```bash
export WECHAT_SECRET=...
wechat-mp-cli auth login --alias prod --app-id wx123 --secret-env WECHAT_SECRET --dry-run --compact
wechat-mp-cli auth login --alias prod --app-id wx123 --secret-env WECHAT_SECRET --confirm <confirm_token> --compact
```

登录不会改动默认账号。需要切换默认账号时显式加 `--default`，或用 `auth switch`。

账号列表：

```bash
wechat-mp-cli auth list --compact            # 已配置账号
wechat-mp-cli auth status --compact          # 默认账号的认证状态
wechat-mp-cli auth status --all --compact    # 全部账号的认证状态
wechat-mp-cli auth switch --alias prod --dry-run --compact
wechat-mp-cli auth logout --alias prod --dry-run --compact
```

`auth logout` 会清除已保存的密钥和缓存的 token，别名仍保留在列表中；加 `--purge` 可以连账号条目一起删除。

## IP 白名单诊断

微信只接受白名单地址发起的请求。当微信以 **40164** 拒绝调用方时，CLI 会报出**微信实际观测到的**地址（绝不会用通用的「查一下我的 IP」代替），提示在公众号后台的 我的业务与服务 → 公众号 → IP 白名单 中添加，可选复制到剪贴板，并在你确认更新后重试：

```
WeChat rejected the call because this IP is not in the API allowlist:
    203.0.113.45
```

不登录也可以查看同样信息：

```bash
wechat-mp-cli doctor --network --compact
```

`doctor --network` 会返回 `whitelist_state`、`observed_source_ip`、`console_url` 和修复建议。可选的 `--public-ip` 查询回答的是另一个问题，结果单独放在 `public_ip` 字段，永远不会顶替微信观测地址。

结论按证据分级，`whitelist_probe` 字段说明证据来自哪一次请求：

| `whitelist_state` | 含义 |
| --- | --- |
| `blocked` | 微信返回 40164：调用方 IP 不在该 AppID 的白名单里，`observed_source_ip` 就是需要添加的地址。 |
| `not_blocked` | 带上 AppID 的请求没有被白名单拒绝，是后续环节失败（通常是凭据本身）。 |
| `allowed` | 带凭据的请求成功：AppID、密钥和调用方 IP 一起被接受。 |
| `unknown` | 没有决定性证据。不带 AppID 的探测在微信侧不触发任何白名单校验，因此永远无法证明白名单已通过。 |

默认探测不带凭据（除非已配置账号）。可用 `--app-id wx123...` 在首次登录前判定某个 AppID 的白名单状态；`allowed` 这一确定结论必须来自带凭据的请求，也就是 `auth login --dry-run` 所做的那一步。

带凭据的探测只判定它自己的账号：当 `--app-id` 与解析出的账号 AppID 不同时，该 AppID 只经过**不带凭据**的探测（结论仅基于带 AppID 的探测，账号自己的凭据不会被算到别的账号头上）。

如果所有请求都被 IP 拦截，可以改走白名单出口：

```bash
wechat-mp-cli remote ssh-command --host server.example.com --user deploy --local-port 1080 --compact
ssh -N -D 127.0.0.1:1080 deploy@server.example.com
wechat-mp-cli setup proxy set --url socks5://127.0.0.1:1080 --dry-run --compact
```

也可以给单个账号配置独立代理，让两个账号走不同出口（因而对应不同的白名单 IP）：

```bash
wechat-mp-cli setup account add --alias prod --app-id wx123 --secret-env WECHAT_SECRET --proxy socks5://127.0.0.1:1080 --dry-run --compact
```

## 核心流程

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

所有写操作都必须使用 dry-run 返回的 `confirm_token` 再执行。确认令牌绑定 operation、payload hash、过期时间和本机 HMAC 密钥。

Markdown frontmatter 可以提供草稿元数据：

```yaml
---
title: 文章标题
author: Alice
summary: 简短摘要
cover: imgs/cover.png
sourceUrl: https://example.com/original
need_open_comment: 1
only_fans_can_comment: 0
---
```

确认执行后，本地正文图片会上传到微信正文图片接口，并把 `<img src>` 替换为微信返回的 URL。封面可以来自 `--cover-media-id`、`--cover-file`、frontmatter `cover`，也可以自动使用第一张本地正文图片。

### 业务功能扩展（未发布）

[官方接口覆盖表](docs/OFFICIAL_ENDPOINT_COVERAGE_zh.md)记录了封面裁剪、永久语音/视频/缩略图上传、显式 MCP 图片/音频返回、列表限页遍历、消息与接口统计及草稿商品卡片查询。运行 `wechat-mp-cli reference` 查看安装版本支持的能力和参数。消息统计不读取或回复私信。

```bash
wechat-mp-cli asset upload ./clip.mp4 --type video --title Demo --dry-run
wechat-mp-cli draft list --all --max-pages 5 --no-content
wechat-mp-cli asset get --media-id IMAGE_ID --mcp-image
wechat-mp-cli asset temp get --media-id VOICE_ID --mcp-audio
```

MCP 模式使用 JSON，不能与 `--output` 同时使用。类型不支持或超过 4 MiB 时改用 `--output`。CLI2MCP Gateway 的聚合运行工具应选择原生 MCP 返回；普通工具需为编码后的数据留足输出空间。原生 MCP 返回与常规 CLI JSON 信封是两种不同格式。

## 远程 API 出口

如果本机 IP 不在微信公众号 API 白名单里，可以通过白名单服务器开 SSH SOCKS 隧道：

```bash
wechat-mp-cli remote ssh-command --host server.example.com --user deploy --local-port 1080 --compact
ssh -N -D 127.0.0.1:1080 deploy@server.example.com
wechat-mp-cli setup proxy set --url socks5://127.0.0.1:1080 --dry-run --compact
```

## 当前命令

| 领域 | 命令 |
| --- | --- |
| 自描述 | `context`, `doctor`, `doctor --network`, `reference`, `changelog`, `update --check` |
| 登录认证 | `auth login/list/status/switch/logout` |
| 账号配置 | `setup account add/list/default/remove/test` |
| API 代理 | `setup proxy status/set/clear`, `remote ssh-command` |
| Token | `token status/refresh` |
| 渲染 | `render markdown/html` |
| 图片 | `image prepare/upload` |
| 素材 | `asset count/list/get/delete`, `asset temp upload/get/get-hd-voice` |
| 草稿 | `draft create/update/count/list/get/delete`, `draft switch status/enable` |
| 发布 | `publish submit/status/list/get-article/delete` |
| 留言 | `comment open/close/list/mark/unmark/delete/reply-add/reply-delete` |
| 数据 | `analytics article summary/total/read/read-hour/share/share-hour/published-read/published-share/published-summary/published-detail`, `analytics user summary/cumulate` |
| 菜单 | `menu get/set/delete/addconditional` |
| 二维码 | `qrcode create` |
| 粉丝 | `user info/list` |
| 粉丝标签 | `tag get/create/update/delete/members/tagging/untagging` |
| Webhook | `webhook verify` |

后续计划：更完整的微信排版主题和浏览器兜底。

## 开发

```bash
git clone https://github.com/drtx32/wechat-mp-cli.git
cd wechat-mp-cli
make fmt
make test
make build
npm install --package-lock-only --ignore-scripts
```

可运行示例放在 [examples/](examples/)，包括 frontmatter 文章和自定义菜单 JSON。

质量标准遵循 `ai-native-cli-spec`：README、Skill、`reference`、`context`、`doctor`、`changelog`、`update` 中声明的公开行为，应有命令级或包级测试保护。

## 链接

- Agent 入口：[AGENTS.md](AGENTS.md)
- Skill：[skills/wechat-mp-cli/SKILL.md](skills/wechat-mp-cli/SKILL.md)
- CLI 契约：[.agent/CLI-SPEC.md](.agent/CLI-SPEC.md)
- 官方端点覆盖说明：[docs/OFFICIAL_ENDPOINT_COVERAGE_zh.md](docs/OFFICIAL_ENDPOINT_COVERAGE_zh.md)
- 安全策略：[SECURITY.md](SECURITY.md)
- 变更记录：[CHANGELOG.md](CHANGELOG.md)
- 第三方声明：[NOTICE.md](NOTICE.md)
- 许可证：[MIT](LICENSE)

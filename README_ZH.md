<div align="center">

# pi-switch

[![版本](https://img.shields.io/badge/version-20261227.0.0-blue.svg)](https://github.com/heihei0299/pi-switch/releases)
[![平台](https://img.shields.io/badge/platform-Linux%20amd64%20%7C%20arm64-lightgrey.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Built with Go](https://img.shields.io/badge/built%20with-Go-00ADD8.svg)](https://go.dev/)
[![许可证](https://img.shields.io/badge/license-MIT-green.svg)](https://opensource.org/license/mit)

**面向 Linux 的 Pi 模型供应商配置、模型网关与本地推理代理。**

管理供应商凭据与模型暴露范围，将暴露的模型发布到 Pi 的 `models.json`，并通过一个本地代理转发 Chat Completions、Responses 与 Anthropic Messages 请求。

[English](README.md) | [中文](#)

</div>

---

## 功能

- **供应商配置与渠道** — 创建、复制、测试并切换供应商配置；按渠道保存凭据、Base URL、模型元数据以及要暴露的模型。
- **Pi 模型网关** — 预览生成的 provider，再显式发布到 Pi。暴露的 `openai-responses` 渠道发布到 `pi-switch-res`；暴露的 `openai-completions` 渠道发布到 `pi-switch-chat`。
- **本地推理代理** — 提供 `POST /v1/chat/completions`、`/v1/responses` 与 `/v1/messages`，在受支持的协议间转换，并在存在转换器时支持流式请求。
- **本地记录与统计** — 将请求与 token 用量记录到 SQLite，并通过 TUI 与管理 API 提供请求、会话和用量视图。
- **多种界面** — CLI、终端 UI、HTTP 管理 API，以及 `desktop/` 下可选的 MyGo Native 桌面测试客户端。

## 环境要求

当前 CLI 与 npm 构建仅支持 **Linux amd64（x64）与 arm64**。新版本不支持 macOS 与 Windows。

- 运行 npm 启动器与构建脚本需要 Node.js 23.6 或更高版本。
- 从源码构建需要 Go 1.27.4 或更高版本。
- 桌面测试客户端还有额外的 Linux 运行时依赖，见 [desktop/README.md](desktop/README.md)。

## 安装

### 通过 npm 安装

```bash
npm install -g @heihei0299/pi-switch
pi-switch --version
```

npm 包包含 Node 启动器以及 Linux amd64/arm64 的 CLI 二进制。

### 从源码构建

```bash
git clone https://github.com/heihei0299/pi-switch.git
cd pi-switch

npm run build
./bin/pi-switch --version
```

`npm run build` 将当前 Linux 平台的二进制写到 `bin/pi-switch`。`npm run build:all` 会生成 `bin/pi-switch-linux-amd64` 与 `bin/pi-switch-linux-arm64`。启动器 `bin/pi-switch.js` 会选择与当前 Linux 架构匹配的二进制，拒绝其他平台，并接受 `PI_SWITCH_GO_BIN` 作为显式二进制覆盖。

## 快速开始

### 1. 添加供应商

```bash
export DEMO_API_KEY='replace-with-your-key'

pi-switch provider add demo \
  --base-url https://api.example.com/v1 \
  --api openai-responses \
  --api-key "$DEMO_API_KEY" \
  --models demo-model
```

`--base-url` 会创建名为 `main` 的渠道。`--api` 接受 `openai-completions`、`openai-responses` 或 `anthropic-messages`，默认值为 `openai-responses`。请将示例 URL、密钥和模型 ID 换成你的供应商提供的值。

若要从该渠道兼容 OpenAI 的 `/models` 端点拉取模型 ID 并保存补充后的目录，运行 `pi-switch provider fetch-models demo --channel main`。

### 2. 暴露模型并发布到 Pi

```bash
pi-switch provider expose demo demo-model --channel main

pi-switch gateway preview
pi-switch gateway publish
```

`provider expose` 设置所选渠道暴露的模型。单渠道配置可以省略 `--channel`；多渠道配置必须指定。

`gateway preview` 只打印提议的 `models.json` 内容，不写入文件。`gateway publish` 将生成的固定 provider 条目写入 `~/.pi/agent/models.json`，并保留无关 provider。使用其他 API 类型的渠道不会发布；暴露的模型 ID 重复时发布会失败。

### 3. 启动代理并在 Pi 中使用模型

```bash
pi-switch proxy start --daemon
curl -fsS http://127.0.0.1:43112/healthz
```

在 Pi 中打开 `/model`，Responses 渠道选择 `pi-switch-res`，Chat Completions 渠道选择 `pi-switch-chat`，然后选择已暴露的模型。

直接调用代理时，请将已暴露的模型 ID 作为 `model`：

```bash
curl -sS http://127.0.0.1:43112/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"demo-model","messages":[{"role":"user","content":"ping"}],"max_tokens":16}'
```

使用 `pi-switch proxy status` 查看受管进程，使用 `pi-switch proxy stop` 停止它。停止受管后台进程时会通过 Linux pidfd 校验进程身份，并在 pidfd 信号不可用时安全拒绝。

## 管理 API 与终端 UI

管理 API 保留历史命令名 `webui`：

```bash
pi-switch webui start --daemon
curl -fsS http://127.0.0.1:43110/healthz
curl -fsS http://127.0.0.1:43110/api/state
```

默认绑定 `127.0.0.1:43110`。`webui` 不再提供浏览器界面：`GET /` 返回 HTTP 410 与退役说明，管理端点仍位于 `/api/*`，健康检查仍位于 `/healthz` 与 `/health`。使用 `pi-switch webui stop` 停止受管进程。

交互式终端界面使用 `pi-switch tui`。其他 CLI 入口包括 `provider`、`gateway`、`package`、`ccs`、`presets`、`config` 与 `doctor`。`GET /api/stats` 与 TUI 提供请求统计；`pi-switch stats` 命令未实现。

绑定规则、鉴权与路由组见[管理 API 参考](archive/docs/management-api.md)。

## 代理协议

代理提供以下推理路由：

| 路由 | 入站格式 |
| --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1/completions` | 兼容路径，按 Chat Completions 处理 |
| `POST /v1/responses` | OpenAI Responses |
| `POST /v1/messages` | Anthropic Messages |
| `GET /v1/models` | 列出已配置的暴露模型 |

上游渠道的 `api` 字段决定出站格式以及请求是否可以处理：

| 上游 `api` | Chat 入站 | Responses 入站 | Anthropic 入站 |
| --- | --- | --- | --- |
| `openai-completions` | 直通，支持流式与非流式 | 转换，支持流式与非流式 | 转换，仅非流式 |
| `openai-responses` | 转换，支持流式与非流式 | 直通，支持流式与非流式 | 不支持 |
| `anthropic-messages` | 转换，仅非流式 | 不支持 | 直通，支持流式与非流式 |

请求会按已暴露的模型 ID 从已配置渠道中选择上游。`model` 字段不能包含 `/`；同一暴露模型 ID 出现在多个渠道时会被判定为有歧义并拒绝，因此通过模型名调用代理时，请让每个模型 ID 只在一个渠道暴露。

代理请求体默认限制为 32 MiB（`33554432` 字节）。设置 `PI_SWITCH_MAX_BODY_BYTES` 为正整数可覆盖该上限；无效或非正整数会回退到默认值。

## 鉴权与监听范围

管理 API 与代理共用同一份凭据：

- `webui start` 默认绑定 `127.0.0.1:43110`；`proxy start` 使用 `settings.proxy.host` 与 `settings.proxy.port`，缺失时回退到 `127.0.0.1:43112`。显式的 `--host` 与 `--port` 会覆盖默认地址。
- 未配置凭据时，回环监听上的 `/api/*` 与 `/v1/*` 无需认证。没有凭据时绑定到非回环地址会在启动时被拒绝。
- 凭据来源为环境变量 `PI_SWITCH_WEBUI_PASSWORD`、文件 `~/.pi-switch/webui_password`（可用 `PI_SWITCH_WEBUI_PASSWORD_FILE` 覆盖文件路径），或在启动时用 `--generate-password` 生成。优先级依次为 `--generate-password`、文件、环境变量。
- 配置凭据后，无论绑定到哪个地址，所有 `/api/*` 与 `/v1/*` 请求都要求用户名固定为 `admin` 的 HTTP Basic 认证。Bearer Token 会被拒绝。`/healthz`、`/health` 与管理 API 根路径的退役响应仍可直接访问。
- `--generate-password` 会生成随机凭据，以 `0600` 权限写入 `~/.pi-switch/webui_password`，并打印该凭据供复制。

HTTP Basic 只做编码，不提供加密。请让两个监听都保持在回环地址。若确需远程访问，应将 API 与代理放在 TLS 反向代理之后；持有共享凭据的人可以管理供应商配置并转发推理请求。

管理 API 的响应不会脱敏：`GET /api/state`、`GET /api/profiles` 与 `GET /api/config` 等端点会返回已保存的供应商凭据。因此，请将无需认证的回环管理 API 访问视为对这些凭据的访问权限。

`gateway publish` 生成的 Pi provider 条目使用固定占位 API key `pi-switch-proxy`，不包含共享 Basic 凭据。请在未配置共享凭据的回环代理上使用这些条目。配置共享凭据后，请使用能发送 HTTP Basic 的代理客户端；已发布的 Pi provider 条目会收到 HTTP 401。

## 文件与环境变量

| 数据 | 默认路径 | 覆盖变量 |
| --- | --- | --- |
| 供应商配置 | `~/.pi-switch/config.json` | `PI_SWITCH_CONFIG` |
| 请求日志数据库 | `~/.pi-switch/requests.db` | `PI_SWITCH_DB` |
| Pi provider 注册表 | `~/.pi/agent/models.json` | `PI_SWITCH_MODELS` |
| 后台进程 PID 与日志目录 | `~/.pi-switch/` | `PI_SWITCH_CONFIG_DIR` |

配置包含供应商凭据，以 `0600` 权限保存；`pi-switch config show` 会遮蔽凭据字段。网关发布只写入 Pi provider 注册表，并保留无关 provider。

## 桌面端与旧实现

`desktop/` 包含可选的 Linux-only MyGo Native 桌面测试客户端。它不属于 npm 包，也不是公开发布的桌面版本；详见 [desktop/README.md](desktop/README.md)。

`legacy/` 保留已退役的 Node/TypeScript 实现，仅作历史参考。当前 Go 实现不会构建、打包或加载它；详见 [legacy/README.md](legacy/README.md)。

## 开发

在项目根目录运行仓库检查：

```bash
npm run check
```

它会运行架构依赖检查、文档检查、`go vet`、Go 测试和 Node 工具测试。构建 CLI 后，还可以运行无头冒烟检查：

```bash
bash tool/functional-check.sh bin/pi-switch
```

桌面模块检查与隔离运行方式见 [desktop/README.md](desktop/README.md)。

## 致谢

- 感谢 [cc-switch](https://github.com/farion1231/cc-switch) 和 [cc-switch-cli](https://github.com/SaladDay/cc-switch-cli) 带来的配置管理与终端界面思路。
- 感谢 [LINUX DO](https://linux.do/) 社区的讨论与启发。

## 许可证

MIT

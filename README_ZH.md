<div align="center">

# pi-switch

[![版本](https://img.shields.io/badge/version-20261206.0.0-blue.svg)](https://github.com/heihei0299/pi-switch/releases)
[![平台](https://img.shields.io/badge/platform-Linux%20amd64%20%7C%20arm64-lightgrey.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Built with Go](https://img.shields.io/badge/built%20with-Go-00ADD8.svg)](https://go.dev/)
[![许可证](https://img.shields.io/badge/license-MIT-green.svg)](https://opensource.org/license/mit)

**面向 pi agent、以 Native Desktop 为主，并提供 Linux CLI 与 TUI 的控制面板。**

管理 provider 配置并发布本地模型名网关。Desktop 仅使用 MyGo Native GUI；CLI、TUI、管理 API 和无头 Proxy 可独立运行。

[English](README.md) | [中文](#)

</div>

---

## 功能简介

- 管理 provider 配置、模型列表和各渠道暴露的模型。
- 在 Gateway 页面预览并发布模型到 Pi。
- 通过本地代理按模型名路由请求。
- 在 Native Desktop 中查看请求与 token 用量，并管理 pi packages。
- Native Desktop、CLI、TUI 与管理 API 共用同一套 Go 核心。

架构与管理 API 详情见[后端架构](archive/docs/architecture.md)、[管理 API 与安全说明](archive/docs/management-api.md)和[系统契约](archive/docs/system-contract.md)。

## 安装

### 通过 npm 安装

~~~bash
npm install -g @heihei0299/pi-switch

# 或通过 pi 安装
pi install npm:@heihei0299/pi-switch
~~~

### 从源码构建

需要 Node.js 23.6 或更高版本，以及 Go 1.27.4 或更高版本。

~~~bash
git clone https://github.com/heihei0299/pi-switch.git
cd pi-switch
npm run build
node bin/pi-switch.js webui start --daemon
~~~

新版本 CLI/npm 仅支持 Linux amd64 和 arm64；macOS、Windows 不再支持，历史版本保持不变。可在 [Releases](https://github.com/heihei0299/pi-switch/releases) 查看可下载版本。

## 快速开始

启动 HTTP 管理 API（`webui` 是保留的历史命令名；此命令不再提供浏览器界面）：

~~~bash
pi-switch webui start --daemon
~~~

管理 API 仍位于 `/api/*`，根路径 `/` 会显示 WebUI 退役说明。此命令不再打开浏览器界面，Desktop 始终使用 MyGo Native（`--web` 已不支持）。运行 <code>pi-switch doctor</code> 检查环境，用 <code>pi-switch webui stop</code> 停止 API；也可以使用终端界面 <code>pi-switch tui</code> 或其他 CLI 命令。

### 在 Pi 中使用模型

1. 在 **Profiles** 中添加 provider 并暴露模型。
2. 在 **Gateway** 中检查变更，然后选择 **Apply to Pi**。
3. 在 **Proxy** 中启动代理，或运行 <code>pi-switch proxy start --daemon</code>。
4. 在 Pi 中，Responses 模型选择 <code>pi-switch-res</code>，Chat 模型选择 <code>pi-switch-chat</code>，然后选择已暴露的模型。

停止受管后台进程时会用 Linux pidfd 校验并固定进程身份；若 pidfd 不可用或被安全策略拦截，`stop` 会安全拒绝，而不会按可能已复用的 PID 发送信号。

管理 API 默认绑定 `127.0.0.1:43110`，未设置密码时无需凭据；一旦设置了密码（来自 `PI_SWITCH_WEBUI_PASSWORD` 或 `~/.pi-switch/webui_password`），回环监听同样要求 **HTTP Basic** `admin:<密码>`。绑定到其他地址（包括 `0.0.0.0`）必须提供密码：来自 `PI_SWITCH_WEBUI_PASSWORD`、`~/.pi-switch/webui_password` 或 `--generate-password`；三者都没有时进程在开始监听前以状态码 1 退出。暴露的监听使用 **HTTP Basic**，用户名固定为 `admin`（`Bearer` 会被拒绝），`/healthz` 与 `/health` 保持可直接访问。接口都在 `/api/` 下，例如 `/api/state`、`/api/webui/info`、`/api/models/gateway`、`/api/gateway/health`；不存在的路径（如 `/api/health`、`/api/gateway`、`/api/gateway/models`）返回 404，没有兼容别名。详见[管理 API 安全说明](archive/docs/management-api.md#security)。

代理面（`/v1/*`）使用同一份共享密码决定是否装守卫，这是有意设计：没有密码时回环代理不要求凭据，`GET /v1/models` 与 `POST /v1/chat/completions` 都无需 `Authorization` 头；配置密码后回环代理同样只接受 **HTTP Basic** `admin:<密码>`（`Bearer` 会被拒绝）；非回环且没有密码时，所有 `/v1/*` 请求都会被拒绝。三种情况下 `/healthz` 与 `/health` 都可直接访问。`pi-switch proxy start` 在既没有 `--host` 也没有 `--port` 时绑定 `settings.proxy.host` 与 `settings.proxy.port`（缺失或为零值时回退 `127.0.0.1:43112`），显式 flag 始终覆盖，`--daemon` 使用同一地址。

## 常见问题

**如何在 Pi 中切换模型？**

打开 <code>/model</code>，选择已发布的 <code>pi-switch-res</code> 或 <code>pi-switch-chat</code> provider，再选择已暴露的模型。

**数据存放在哪里？**

配置和本地请求数据存放在 <code>~/.pi-switch/</code>。Pi 的 provider 注册表位于 <code>~/.pi/agent/models.json</code>。

## 开发

需要 Node.js 23.6 或更高版本，以及 Go 1.27.4 或更高版本。

~~~bash
npm run build
npm test
bash tool/functional-check.sh bin/pi-switch
~~~

## 致谢

- 感谢 [cc-switch](https://github.com/farion1231/cc-switch) 和 [cc-switch-cli](https://github.com/SaladDay/cc-switch-cli) 带来的配置管理与终端界面思路。
- 感谢 [LINUX DO](https://linux.do/) 社区的讨论与启发。

## 许可证

MIT

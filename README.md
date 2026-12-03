<div align="center">

# pi-switch

[![Version](https://img.shields.io/badge/version-20261116.0.0-blue.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Platform](https://img.shields.io/badge/platform-Linux%20amd64%20%7C%20arm64-lightgrey.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Built with Go](https://img.shields.io/badge/built%20with-Go-00ADD8.svg)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green.svg)](https://opensource.org/license/mit)

**A Native Desktop control plane for pi agent, with Linux CLI and TUI support.**

Manage provider profiles and publish a local model-name gateway. The MyGo Native Desktop app is the only Desktop GUI; the CLI, TUI, management API, and headless Proxy remain available independently.

[English](#) | [中文](README_ZH.md)

</div>

---

## What it does

- Manage provider profiles, model lists, and per-channel model exposure.
- Preview and publish models to Pi through the Gateway page.
- Route requests through a local proxy using the model name.
- View request and token usage, and manage pi packages from Native Desktop.
- Use the same Go core through Native Desktop, CLI, TUI, and the management API.

For architecture and management API details, see [archive/docs/architecture.md](archive/docs/architecture.md), [archive/docs/management-api.md](archive/docs/management-api.md), and [archive/docs/system-contract.md](archive/docs/system-contract.md).

## Install

### From npm

~~~bash
npm install -g @heihei0299/pi-switch

# Or install through pi
pi install npm:@heihei0299/pi-switch
~~~

### Build from source

Requires Node.js 23.6 or later and Go 1.27.4 or later.

~~~bash
git clone https://github.com/heihei0299/pi-switch.git
cd pi-switch
npm run build
node bin/pi-switch.js webui start --daemon
~~~

New CLI/npm versions support Linux amd64 and arm64 only. macOS and Windows are unsupported; historical releases are unchanged. See [releases](https://github.com/heihei0299/pi-switch/releases) for available downloads.

## Quick start

Start the management API (the legacy `webui` command name remains; its browser UI is retired):

~~~bash
pi-switch webui start --daemon
~~~

The management API remains available under `/api/*`; `/` displays the WebUI retirement notice. This command does not open a browser UI, and Desktop always uses MyGo Native (`--web` is no longer supported). Run environment checks with <code>pi-switch doctor</code> and stop the API with <code>pi-switch webui stop</code>. The terminal interfaces are also available: <code>pi-switch tui</code> or other <code>pi-switch</code> commands.

### Use a model in Pi

1. Add a provider and expose its models in **Profiles**.
2. In **Gateway**, review the proposed changes and select **Apply to Pi**.
3. Start the proxy from **Proxy**, or run <code>pi-switch proxy start --daemon</code>.
4. In Pi, select <code>pi-switch-res</code> for Responses models or <code>pi-switch-chat</code> for Chat models, then choose an exposed model.

Stopping a managed daemon verifies its process identity with a Linux pidfd. If pidfds are unavailable or blocked, `stop` fails closed instead of signaling a possibly reused PID.

The management API binds to `127.0.0.1:43110` by default and needs no credentials until a password is configured; once one is set (from `PI_SWITCH_WEBUI_PASSWORD` or `~/.pi-switch/webui_password`), even the loopback listener requires **HTTP Basic** `admin:<password>`. Binding anywhere else — including `0.0.0.0` — requires a password from `PI_SWITCH_WEBUI_PASSWORD`, `~/.pi-switch/webui_password`, or `--generate-password`; with none of the three the process exits 1 before listening. An exposed listener authenticates with **HTTP Basic** and the fixed username `admin` (a `Bearer` token is rejected), while `/healthz` and `/health` stay reachable. Routes live under `/api/` — for example `/api/state`, `/api/webui/info`, `/api/models/gateway`, and `/api/gateway/health`. Paths that do not exist, such as `/api/health`, `/api/gateway`, and `/api/gateway/models`, answer 404; there are no compatibility aliases. See the [management API security guide](archive/docs/management-api.md#security).

The proxy face (`/v1/*`) installs its guard from the shared password, and that is the intended rule: with no password a loopback proxy serves openly, so `GET /v1/models` and `POST /v1/chat/completions` carry no `Authorization` header; with a password configured even the loopback proxy accepts only **HTTP Basic** `admin:<password>` (a `Bearer` token is rejected), and a non-loopback proxy with no password rejects every `/v1/*` request. `/healthz` and `/health` stay reachable in all three cases. `pi-switch proxy start` binds `settings.proxy.host` and `settings.proxy.port` when neither `--host` nor `--port` is passed (falling back to `127.0.0.1:43112`), an explicit flag always wins, and `--daemon` uses the same address.

## Common questions

**How do I switch models in Pi?**

Open <code>/model</code>, select the published <code>pi-switch-res</code> or <code>pi-switch-chat</code> provider, and choose an exposed model.

**Where is data stored?**

Configuration and local request data are stored under <code>~/.pi-switch/</code>. Pi's provider registry is <code>~/.pi/agent/models.json</code>.

## Development

Requires Node.js 23.6 or later and Go 1.27.4 or later.

~~~bash
npm run build
npm test
bash tool/functional-check.sh bin/pi-switch
~~~

## Acknowledgments

- [cc-switch](https://github.com/farion1231/cc-switch) and [cc-switch-cli](https://github.com/SaladDay/cc-switch-cli) for the profile-management and terminal UI ideas.
- The [LINUX DO](https://linux.do/) community for the discussions that inspired the project.

## License

MIT

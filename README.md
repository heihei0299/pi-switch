<div align="center">

# pi-switch

[![Version](https://img.shields.io/badge/version-20261227.0.0-blue.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Platform](https://img.shields.io/badge/platform-Linux%20amd64%20%7C%20arm64-lightgrey.svg)](https://github.com/heihei0299/pi-switch/releases)
[![Built with Go](https://img.shields.io/badge/built%20with-Go-00ADD8.svg)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green.svg)](https://opensource.org/license/mit)

**Provider profiles, a Pi model gateway, and a local inference proxy for Linux.**

Manage provider credentials and model exposure, publish exposed models into Pi's `models.json`, and route Chat Completions, Responses, and Anthropic Messages requests through a local proxy.

[English](#) | [中文](README_ZH.md)

</div>

---

## What it does

- **Provider profiles and channels** — create, duplicate, test, and switch provider profiles; keep credentials, base URLs, model metadata, and exposed models per channel.
- **Pi model gateway** — preview the generated providers and explicitly publish them to Pi. Exposed `openai-responses` channels are published under `pi-switch-res`; exposed `openai-completions` channels are published under `pi-switch-chat`.
- **Local inference proxy** — serve `POST /v1/chat/completions`, `/v1/responses`, and `/v1/messages`, converting between supported protocols and streaming where a converter exists.
- **Local records and statistics** — log requests and token usage to SQLite, and expose request, conversation, and usage views through the TUI and management API.
- **Multiple interfaces** — CLI, terminal UI, HTTP management API, and an optional MyGo Native desktop test client under `desktop/`.

## Requirements

Current CLI and npm builds support **Linux amd64 (x64) and arm64 only**. macOS and Windows are not supported by new versions.

- Node.js 23.6 or later to run the npm launcher and build scripts.
- Go 1.27.4 or later to build from source.
- The desktop test client has additional Linux runtime requirements; see [desktop/README.md](desktop/README.md).

## Install

### From npm

```bash
npm install -g @heihei0299/pi-switch
pi-switch --version
```

The npm package contains the Node launcher and the Linux amd64/arm64 CLI binaries.

### Build from source

```bash
git clone https://github.com/heihei0299/pi-switch.git
cd pi-switch

npm run build
./bin/pi-switch --version
```

`npm run build` writes the current platform's Linux binary to `bin/pi-switch`. `npm run build:all` writes `bin/pi-switch-linux-amd64` and `bin/pi-switch-linux-arm64`. The launcher `bin/pi-switch.js` selects the binary matching the current Linux architecture, rejects other platforms, and accepts `PI_SWITCH_GO_BIN` as an explicit binary override.

## Quick start

### 1. Add a provider

```bash
export DEMO_API_KEY='replace-with-your-key'

pi-switch provider add demo \
  --base-url https://api.example.com/v1 \
  --api openai-responses \
  --api-key "$DEMO_API_KEY" \
  --models demo-model
```

`--base-url` creates a channel named `main`. `--api` accepts `openai-completions`, `openai-responses`, or `anthropic-messages`, and defaults to `openai-responses`. Replace the example URL, key, and model ID with values from your provider.

To fetch model IDs from the channel's OpenAI-compatible `/models` endpoint and save the enriched catalog, run `pi-switch provider fetch-models demo --channel main`.

### 2. Expose and publish models to Pi

```bash
pi-switch provider expose demo demo-model --channel main

pi-switch gateway preview
pi-switch gateway publish
```

`provider expose` sets the exposed models for the selected channel. For a single-channel profile `--channel` may be omitted; a profile with multiple channels requires it.

`gateway preview` prints the proposed `models.json` content without writing it. `gateway publish` writes the generated fixed-provider entries to `~/.pi/agent/models.json` and preserves unrelated providers. Channels using other API types are not included, and duplicate exposed model IDs prevent publication.

### 3. Start the proxy and use the model in Pi

```bash
pi-switch proxy start --daemon
curl -fsS http://127.0.0.1:43112/healthz
```

In Pi, open `/model`, select `pi-switch-res` for Responses channels or `pi-switch-chat` for Chat Completions channels, and choose the exposed model.

To call the proxy directly, use an exposed model ID as `model`:

```bash
curl -sS http://127.0.0.1:43112/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"demo-model","messages":[{"role":"user","content":"ping"}],"max_tokens":16}'
```

Use `pi-switch proxy status` to inspect the managed process and `pi-switch proxy stop` to stop it. Stopping a managed daemon verifies process identity through a Linux pidfd and fails closed when pidfd signaling is unavailable.

## Management API and terminal UI

The management API uses the historical command name `webui`:

```bash
pi-switch webui start --daemon
curl -fsS http://127.0.0.1:43110/healthz
curl -fsS http://127.0.0.1:43110/api/state
```

It binds to `127.0.0.1:43110` by default. `webui` no longer serves a browser UI: `GET /` returns HTTP 410 with a retirement notice, while the management endpoints remain under `/api/*` and health probes are available at `/healthz` and `/health`. Use `pi-switch webui stop` to stop the managed process.

For an interactive terminal interface, run `pi-switch tui`. Additional CLI entry points include `provider`, `gateway`, `package`, `ccs`, `presets`, `config`, and `doctor`. Request statistics are available from `GET /api/stats` and the TUI; the `pi-switch stats` command is not implemented.

See the [Management API reference](archive/docs/management-api.md) for bind rules, authentication, and route families.

## Proxy protocols

The proxy accepts these inference routes:

| Route | Inbound format |
| --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1/completions` | Legacy completions path handled as Chat Completions |
| `POST /v1/responses` | OpenAI Responses |
| `POST /v1/messages` | Anthropic Messages |
| `GET /v1/models` | Lists configured exposed models |

The upstream channel's `api` field determines the outbound format and whether a request can be served:

| Upstream `api` | Chat inbound | Responses inbound | Anthropic inbound |
| --- | --- | --- | --- |
| `openai-completions` | passthrough, streaming and non-streaming | converted, streaming and non-streaming | converted, non-streaming only |
| `openai-responses` | converted, streaming and non-streaming | passthrough, streaming and non-streaming | unsupported |
| `anthropic-messages` | converted, non-streaming only | unsupported | passthrough, streaming and non-streaming |

A request selects an exposed model ID from the configured channels. The `model` field must not contain `/`, and an exposed ID present in more than one channel is rejected as ambiguous; expose each model ID from a single channel when calling the proxy by name.

Proxy request bodies are limited to 32 MiB (`33554432` bytes) by default. Set `PI_SWITCH_MAX_BODY_BYTES` to a positive integer to override it; an invalid or non-positive value falls back to the default.

## Authentication and exposure

The management API and proxy share one credential:

- `webui start` binds `127.0.0.1:43110` by default; `proxy start` uses `settings.proxy.host` and `settings.proxy.port`, falling back to `127.0.0.1:43112`. Explicit `--host` and `--port` flags override those defaults.
- With no credential configured, loopback listeners serve `/api/*` and `/v1/*` without authentication. A non-loopback bind without a credential is refused at startup.
- Configure the credential from `PI_SWITCH_WEBUI_PASSWORD` or the file `~/.pi-switch/webui_password` (override the file path with `PI_SWITCH_WEBUI_PASSWORD_FILE`), or ask the process to generate one with `--generate-password`. Precedence is `--generate-password`, then the file, then the environment variable.
- When a credential is configured, every `/api/*` and `/v1/*` request on every bind requires HTTP Basic authentication with username `admin`. Bearer tokens are rejected. `/healthz`, `/health`, and the management API's root retirement response remain reachable without authentication.
- `--generate-password` writes a generated credential to `~/.pi-switch/webui_password` with file mode `0600` and prints it so it can be copied.

HTTP Basic credentials are only encoded, not encrypted. Keep both listeners on loopback. If remote access is required, place the API and proxy behind a TLS reverse proxy; anyone with the shared credential can manage profiles and route inference.

Management API responses are not redacted: endpoints such as `GET /api/state`, `GET /api/profiles`, and `GET /api/config` can return stored provider credentials. Treat unguarded loopback access to the management API as access to those credentials.

The Pi provider entries generated by `gateway publish` use the fixed placeholder API key `pi-switch-proxy` and do not contain the shared Basic credential. Use them with an unguarded loopback proxy. If a shared credential is configured, use a proxy client that can send HTTP Basic authentication; published Pi provider entries will receive HTTP 401.

## Files and environment

| Data | Default | Override |
| --- | --- | --- |
| Provider configuration | `~/.pi-switch/config.json` | `PI_SWITCH_CONFIG` |
| Request log database | `~/.pi-switch/requests.db` | `PI_SWITCH_DB` |
| Pi provider registry | `~/.pi/agent/models.json` | `PI_SWITCH_MODELS` |
| Daemon PID and log directory | `~/.pi-switch/` | `PI_SWITCH_CONFIG_DIR` |

Configuration contains provider credentials and is saved with file mode `0600`; `pi-switch config show` redacts credential fields. Gateway publishing writes only the Pi provider registry and leaves unrelated providers intact.

## Desktop and legacy code

`desktop/` contains an optional Linux-only MyGo Native desktop test client. It is not part of the npm package or a public desktop release; see [desktop/README.md](desktop/README.md).

`legacy/` preserves the retired Node/TypeScript implementation for historical reference only. It is not built, packaged, or loaded by the current Go implementation; see [legacy/README.md](legacy/README.md).

## Development

Run the repository checks from the project root:

```bash
npm run check
```

This runs the architecture dependency check, documentation check, `go vet`, the Go tests, and the Node tool tests. After building the CLI, the headless smoke check is also available:

```bash
bash tool/functional-check.sh bin/pi-switch
```

Desktop module checks and isolated runtime instructions are in [desktop/README.md](desktop/README.md).

## Acknowledgments

- [cc-switch](https://github.com/farion1231/cc-switch) and [cc-switch-cli](https://github.com/SaladDay/cc-switch-cli) for the profile-management and terminal UI ideas.
- The [LINUX DO](https://linux.do/) community for the discussions that inspired the project.

## License

MIT

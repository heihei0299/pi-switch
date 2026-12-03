# Management API

`pi-switch webui start|status|stop` is retained as a CLI compatibility name; it manages the HTTP API and does not launch a browser UI. `GET /` returns an HTTP 410 retirement notice, `GET /healthz` is available for probes, and management endpoints remain under `/api/*`.

> 历史文档（归档快照）：以下描述记录归档当时的行为，绑定与鉴权以当前 [README](../../README.md) 为准。Historical snapshot; the current README wins.

The API takes its bind host and port from the `webui start` flags (`--host`, `--port`), defaulting to `127.0.0.1:43110` when neither is passed. `settings.web` does not drive the bind: no code path reads it to open the listener, and the address the process actually uses is never written back to the config file — the management overview only echoes `settings.web` as `webAddress`. Loopback binds are unauthenticated for local use. A non-loopback bind requires HTTP Basic authentication with username `admin`; the password is read from the mode-0600 password file at `~/.pi-switch/webui_password` (overridable with `PI_SWITCH_WEBUI_PASSWORD_FILE`) and falls back to `PI_SWITCH_WEBUI_PASSWORD`. Use `--generate-password` to create a password when starting an exposed listener. Startup refuses an exposed listener without a password.

> 归档原文（保留可追溯）："The API reads its bind host and port from `settings.web` (default `127.0.0.1:43110`)." 该句与实际行为不符，已按 `cmd/pi-switch/main.go`（`parseHostPort`）与 `internal/server/server.go`（绑定地址只经 CLI flag 传入）修正。

## Security

Keep the API on loopback unless remote access is required. For remote access, use a TLS reverse proxy and a strong password; Basic authentication alone does not encrypt traffic. Health probes remain unauthenticated, while management routes require authentication on non-loopback binds.

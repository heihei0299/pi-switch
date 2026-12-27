# pi-switch Desktop (MyGo Native, test distribution)

`desktop/` builds the Linux-only MyGo Native desktop client (`com.heihei0299.piswitch.mygo-spike`, executable `pi-switch-mygo-spike`). It is a test distribution: desktop builds are uploaded only as GitHub Actions artifacts and are not published to npm or as a GitHub Release. The npm package and CLI remain separate products.

## Window and tray behavior

The MyGo Native window is the only Desktop UI. The retired `--web` option exits with `--web is no longer supported; Desktop always uses the Native GUI`. `--version` prints the embedded native build identity and exits without starting the GUI.

The main pages are Overview, Providers, Gateway, Usage & Sessions, and Maintenance; Maintenance groups Settings, Advanced JSON, Backups, Packages, and Doctor. The application has no automatic update channel.

Linux runtime requirements are GTK 3 for MyGo Native windows. This app shows no web view and does not load WebKitGTK, although the generated Linux packages still declare WebKitGTK as a dependency because `desktop/mygo.json` does not set `linux.webview` to `false`. Tray support additionally requires `libayatana-appindicator3-1` and a StatusNotifier host; the generated Linux packages declare the library, and the tray icon is embedded in the binary.

- The tray menu shows Proxy status plus Show, Refresh Proxy Status, Start Proxy, Stop Proxy, and Quit.
- Closing the window hides it when a tray exists. Without a tray, closing the window quits.
- `--start-minimized` hides the initial window only when a working tray exists; otherwise the window stays visible.
- Without a tray, F10 or Alt opens the File menu while the window is open. No global show shortcut is registered.
- A second invocation is forwarded to the running instance and asks it to show the window.

The packaged app embeds a platform-matched `pi-switch` CLI resource and controls the same daemon service the CLI uses. Closing the window, quitting Desktop, or letting Desktop exit does not stop the Proxy. Stop the Proxy explicitly from the app or with `pi-switch proxy stop`.

## Build

The desktop module pins Go 1.27.4 and MyGo v0.11.1 in `desktop/go.mod`; it does not require a separate desktop npm or Bun toolchain and does not build a web frontend.

Build a matching CLI resource for packaging and then build the desktop artifacts:

```bash
GOOS=linux GOARCH="$(go env GOARCH)" bash tool/build-go.sh desktop/resources/pi-switch
go -C desktop run -mod=readonly github.com/egoist/mygo/cmd/mygo build -skip-notarize
```

MyGo writes build outputs under `desktop/build`. Build Linux amd64 and arm64 targets on matching hosts; Windows and macOS desktop builds are not supported. Desktop CI (`.github/workflows/desktop.yml`) builds these two Linux test targets and keeps the resulting packages as Actions artifacts.

Run the desktop module checks from the repository root:

```bash
CGO_ENABLED=0 go -C desktop test -mod=readonly ./...
CGO_ENABLED=0 go -C desktop vet -mod=readonly ./...
go -C desktop run -mod=readonly github.com/egoist/mygo/cmd/mygo vet .
```

## Isolated development run

Build the CLI first (`npm run build`), then run the desktop client with its own configuration, database, Pi model registry, agent root, and XDG home. Do not point test runs at real user data or real upstream credentials.

```bash
data_dir=$(mktemp -d /tmp/pi-switch-desktop.XXXXXX) || exit 1
mkdir -p "$data_dir/home" "$data_dir/xdg" "$data_dir/config" "$data_dir/agent"

env -u PI_SWITCH_WEBUI_PASSWORD \
    -u PI_SWITCH_WEBUI_PASSWORD_FILE \
    -u PI_AGENT_SETTINGS \
    -u PI_CODING_AGENT_DIR \
    HOME="$data_dir/home" \
    XDG_CONFIG_HOME="$data_dir/xdg" \
    PI_AGENT_ROOT="$data_dir/agent" \
    PI_SWITCH_CONFIG_DIR="$data_dir/config" \
    PI_SWITCH_CONFIG="$data_dir/config/config.json" \
    PI_SWITCH_DB="$data_dir/config/requests.db" \
    PI_SWITCH_MODELS="$data_dir/models.json" \
    PI_SWITCH_CLI_PATH="$PWD/bin/pi-switch" \
    go -C desktop run .
```

Use the same environment when invoking the CLI to inspect or stop that isolated Proxy. A headless widget test, Xvfb smoke, or successful compile does not validate interaction through a real Wayland/IME/theme/tray session.

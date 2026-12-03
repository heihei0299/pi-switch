package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/heihei0299/pi-switch/internal/bootstrap"
	"github.com/heihei0299/pi-switch/internal/config"
	domainconfig "github.com/heihei0299/pi-switch/internal/domain/config"
)

// Tray menu item IDs are stable so a saved item stays reachable through
// Menu.ItemByID and a test can name it without a label.
const (
	trayItemStatus  = "tray-status"
	trayItemShow    = "tray-show"
	trayItemRefresh = "tray-refresh"
	trayItemStart   = "tray-start"
	trayItemStop    = "tray-stop"
	trayItemQuit    = "tray-quit"
)

type desktopShell struct {
	window         *mygo.Window
	tray           *mygo.Tray
	startMinimized bool
	exiting        bool
	trayMessage    string
	overview       nativeOverviewController
	standard       *nativeStandardPages
	proxy          nativeProxyController
	complexPreview *nativeComplexPreview
	tasks          desktopTasks
	// The tray menu's items, saved so refreshTrayMenu can state the Proxy's
	// state in them. The status line and the actions are the same items the
	// tray was created with.
	trayStatus  *mygo.MenuItem
	trayShow    *mygo.MenuItem
	trayRefresh *mygo.MenuItem
	trayStart   *mygo.MenuItem
	trayStop    *mygo.MenuItem
	trayQuit    *mygo.MenuItem
	// taskRequested is nil in the app; tests set it to observe that a page asked
	// for background work, which a headless tester never runs.
	taskRequested func(name string)
}

func startsMinimized(args []string) bool {
	for _, arg := range args {
		if arg == "--start-minimized" {
			return true
		}
	}
	return false
}

// ponytail: CLI discovery uses resources, PATH or PI_SWITCH_CLI_PATH until WP-07 bundles target binaries.
func proxyExecutable() (string, error) {
	name := "pi-switch"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if path := os.Getenv("PI_SWITCH_CLI_PATH"); path != "" {
		return executablePath(path)
	}
	if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
		if path, err := executablePath(filepath.Join(resources, name)); err == nil {
			return path, nil
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return filepath.Abs(path)
	}
	return "", fmt.Errorf("pi-switch CLI not found; bundle it beside the desktop app or set PI_SWITCH_CLI_PATH")
}

func executablePath(path string) (string, error) {
	found, err := exec.LookPath(path)
	if err != nil {
		return "", fmt.Errorf("pi-switch CLI %q is unavailable: %w", path, err)
	}
	return filepath.Abs(found)
}

func desktopProxyAddress() (string, uint16, error) {
	cfg, _, err := bootstrap.LoadConfig(config.ResolvePath())
	if err != nil {
		return "", 0, err
	}
	port := cfg.Settings.Proxy.Port
	if err := domainconfig.ValidatePort(port); err != nil {
		return "", 0, err
	}
	return cfg.Settings.Proxy.Host, uint16(port), nil
}

func (a *desktopShell) showWindow() {
	if a.window == nil {
		return
	}
	a.window.Restore()
	a.window.Show()
	a.window.Focus()
}

func (a *desktopShell) applicationMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: "File", Submenu: []*mygo.MenuItem{
			{Label: "Show pi-switch", Click: func(*mygo.MenuItem, *mygo.Window) { a.showWindow() }},
			{Label: "Refresh Proxy Status", Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.refresh(a) }},
			{Label: "Start Proxy", Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.start(a) }},
			{Label: "Stop Proxy", Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.stop(a) }},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleEditMenu},
	})
}

// trayMenuState is the Proxy as the tray states it: a status line and the one
// action the state allows. Only a completed check may call the Proxy running
// or stopped; an unchecked or failed check stays unknown, so unknown is never
// shown as stopped. busy holds every action until the running task reports.
func trayMenuState(status nativeProxyStatus, busy bool) (label string, start, stop, refresh bool) {
	refresh = !busy
	switch status.action() {
	case proxyActionStop:
		label = "Proxy: running"
		if status.result.Host != nil && status.result.Port != nil {
			label += " on " + net.JoinHostPort(*status.result.Host, strconv.Itoa(int(*status.result.Port)))
		}
		stop = !busy
	case proxyActionStart:
		label, start = "Proxy: stopped", !busy
	default:
		label = "Proxy: unknown"
		if status.checked && status.failed {
			label = "Proxy: unknown (check failed)"
		}
	}
	return label, start, stop, refresh
}

func (a *desktopShell) trayMenu() *mygo.Menu {
	label, start, stop, refresh := trayMenuState(a.proxy.status, a.proxy.busy)
	status := &mygo.MenuItem{ID: trayItemStatus, Label: label, Disabled: true}
	show := &mygo.MenuItem{ID: trayItemShow, Label: "Show pi-switch", Click: func(*mygo.MenuItem, *mygo.Window) { a.showWindow() }}
	refreshItem := &mygo.MenuItem{ID: trayItemRefresh, Label: "Refresh Proxy Status", Disabled: !refresh, Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.refresh(a) }}
	startItem := &mygo.MenuItem{ID: trayItemStart, Label: "Start Proxy", Disabled: !start, Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.start(a) }}
	stopItem := &mygo.MenuItem{ID: trayItemStop, Label: "Stop Proxy", Disabled: !stop, Click: func(*mygo.MenuItem, *mygo.Window) { a.proxy.stop(a) }}
	quit := &mygo.MenuItem{ID: trayItemQuit, Label: "Quit", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }}
	a.trayStatus, a.trayShow, a.trayRefresh, a.trayStart, a.trayStop, a.trayQuit = status, show, refreshItem, startItem, stopItem, quit
	return mygo.NewMenu([]*mygo.MenuItem{
		status,
		mygo.Separator(),
		show,
		refreshItem,
		startItem,
		stopItem,
		mygo.Separator(),
		quit,
	})
}

// refreshTrayMenu states the Proxy's state in the tray: its status line, the
// actions it allows and the tooltip. mygo's Set methods reach the menu item
// the backend shows (on Linux the GTK menu AppIndicator exports over
// DBusMenu), so the saved items are updated in place, not rebuilt: a click
// that starts a task must not destroy the menu it is being dispatched from.
// It is main-thread work, like the menu callbacks and Window.Update that call
// it.
func (a *desktopShell) refreshTrayMenu() {
	if a.tray == nil || a.trayStatus == nil {
		return
	}
	label, start, stop, refresh := trayMenuState(a.proxy.status, a.proxy.busy)
	a.trayStatus.SetLabel(label)
	a.trayStart.SetEnabled(start)
	a.trayStop.SetEnabled(stop)
	a.trayRefresh.SetEnabled(refresh)
	a.tray.SetToolTip("pi-switch — " + label)
}

func (a *desktopShell) createTray() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		Icon:    trayIconPNG,
		ToolTip: "pi-switch",
		Menu:    a.trayMenu(),
	})
	if err != nil {
		a.setTrayError(err)
		return
	}
	a.tray = tray
	a.refreshTrayMenu()
}

func (a *desktopShell) setTrayError(err error) {
	a.trayMessage = "System tray unavailable; F10 or Alt opens the File menu while the window is open. Closing the window quits. " + err.Error()
	log.Printf("desktop tray unavailable: %v", err)
}

func (a *desktopShell) startsHidden() bool {
	return a.startMinimized && a.tray != nil
}

func (a *desktopShell) primaryWindowOptions() mygo.WindowOptions {
	return a.windowOptions(a.startsHidden())
}

func (a *desktopShell) windowOptions(hidden bool) mygo.WindowOptions {
	return mygo.WindowOptions{Title: "pi-switch — Native Management", Width: 1000, Height: 760, MinWidth: 560, MinHeight: 420, BackgroundColor: "light-dark(#f6f7f9, #0f1115)", StateKey: "native-overview", Hidden: hidden, AutoHideMenuBar: true, Content: ui.View(a.standardView)}
}

func (a *desktopShell) start() {
	a.createTray()
	a.window = mygo.NewWindow(a.primaryWindowOptions())
	a.window.OnClose(func(e *mygo.CloseEvent) {
		if a.onWindowClose(e) {
			mygo.App.Quit()
		}
	})
	a.refreshNativeOverview()
	a.proxy.refresh(a)
}

func (a *desktopShell) refreshNativeOverview() {
	a.overview.refresh(a)
	a.refreshGatewaySummary()
}

// refreshGatewaySummary keeps the overview's publish hint current at the points
// that already refresh the overview: start, navigation, manual refresh and after
// a config write. It never polls, and it asks for the Gateway page's own
// selection, so unpublished choices (including an explicit empty one) survive.
func (a *desktopShell) refreshGatewaySummary() {
	if a.complexPreview == nil {
		return
	}
	gateway := &a.complexPreview.nativeGatewayState
	if gateway.refreshGateway == nil {
		return
	}
	gateway.refreshGateway(nativeGatewaySelections(gateway))
}

func (a *desktopShell) switchProfile(name string) { a.overview.switchProfile(a, name) }

func (a *desktopShell) onWindowClose(e *mygo.CloseEvent) bool {
	if a.exiting {
		return false
	}
	if a.tray == nil {
		return true
	}
	e.PreventDefault()
	if a.window != nil {
		a.window.Hide()
	}
	return false
}

func (a *desktopShell) view(c *ui.Context) { a.overview.view(a, c) }

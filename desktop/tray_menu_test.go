package main

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/heihei0299/pi-switch/internal/usecase/proxycontrol"
)

func TestTrayMenuState(t *testing.T) {
	host, port := "127.0.0.1", uint16(43112)
	running := nativeProxyStatus{checked: true, result: proxycontrol.Result{Running: true, Host: &host, Port: &port}}
	for _, tc := range []struct {
		name                 string
		status               nativeProxyStatus
		busy                 bool
		label                string
		start, stop, refresh bool
	}{
		{"unchecked", nativeProxyStatus{}, false, "Proxy: unknown", false, false, true},
		{"failed", nativeProxyStatus{checked: true, failed: true, checkedAt: "2026-10-18T10:00:00Z"}, false, "Proxy: unknown (check failed)", false, false, true},
		{"running", running, false, "Proxy: running on 127.0.0.1:43112", false, true, true},
		{"stopped", nativeProxyStatus{checked: true, result: proxycontrol.Result{Running: false}}, false, "Proxy: stopped", true, false, true},
		{"busy", running, true, "Proxy: running on 127.0.0.1:43112", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			label, start, stop, refresh := trayMenuState(tc.status, tc.busy)
			if label != tc.label || start != tc.start || stop != tc.stop || refresh != tc.refresh {
				t.Fatalf("trayMenuState = %q, start=%v stop=%v refresh=%v; want %q, start=%v stop=%v refresh=%v",
					label, start, stop, refresh, tc.label, tc.start, tc.stop, tc.refresh)
			}
		})
	}
}

// An unknown Proxy is never presented as stopped: neither the unchecked nor
// the failed check offers Start.
func TestTrayMenuStateKeepsUnknownOffStop(t *testing.T) {
	for _, status := range []nativeProxyStatus{
		{},
		{checked: true, failed: true, result: proxycontrol.Result{Running: false}},
	} {
		label, start, _, _ := trayMenuState(status, false)
		if label == "Proxy: stopped" || start {
			t.Fatalf("unknown status %+v reads as stopped", status)
		}
	}
}

func TestTrayMenuSavesStateItems(t *testing.T) {
	host, port := "127.0.0.1", uint16(43112)
	app := &desktopShell{proxy: nativeProxyController{status: nativeProxyStatus{
		checked: true,
		result:  proxycontrol.Result{Running: true, Host: &host, Port: &port},
	}}}
	menu := app.trayMenu()
	for id, item := range map[string]*mygo.MenuItem{
		trayItemStatus:  app.trayStatus,
		trayItemShow:    app.trayShow,
		trayItemRefresh: app.trayRefresh,
		trayItemStart:   app.trayStart,
		trayItemStop:    app.trayStop,
		trayItemQuit:    app.trayQuit,
	} {
		if found := menu.ItemByID(id); found == nil || found != item {
			t.Fatalf("tray item %q is not the saved one", id)
		}
	}
	if !app.trayStatus.Disabled || app.trayStatus.Label != "Proxy: running on 127.0.0.1:43112" {
		t.Fatalf("status item = %+v", app.trayStatus)
	}
	if app.trayStart.IsEnabled() || !app.trayStop.IsEnabled() || !app.trayRefresh.IsEnabled() {
		t.Fatal("a verified running Proxy did not disable Start alone")
	}
	if !app.trayShow.IsEnabled() || !app.trayQuit.IsEnabled() {
		t.Fatal("Show or Quit was disabled")
	}
}

func TestStartsHiddenFollowsTrayAvailability(t *testing.T) {
	if (&desktopShell{startMinimized: true}).startsHidden() {
		t.Fatal("minimized startup hid the window without a tray")
	}
	if !(&desktopShell{startMinimized: true, tray: &mygo.Tray{}}).startsHidden() {
		t.Fatal("minimized startup with a tray kept the window visible")
	}
	if (&desktopShell{tray: &mygo.Tray{}}).startsHidden() {
		t.Fatal("a tray hid the window without --start-minimized")
	}
}

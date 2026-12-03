package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/egoist/mygo"
	domaingateway "github.com/heihei0299/pi-switch/internal/domain/gateway"
)

func main() {
	os.Exit(runDesktop(os.Args[1:], os.Stdout, os.Stderr))
}

// desktopRequestSingleInstanceLock and desktopRunApp are the GUI boundary
// seams: production points them at mygo, while tests observe whether a code
// path reached the event loop without starting a real one.
var (
	desktopRequestSingleInstanceLock = func() bool { return mygo.App.RequestSingleInstanceLock() }
	desktopRunApp                    = func() error { return mygo.App.Run() }
)

// runDesktop is the whole entry point, so a caller can assert the CLI contract
// (arguments, stdout, exit code) without launching a window.
func runDesktop(args []string, stdout, stderr io.Writer) int {
	// Answer the binary's own question before anything with side effects: no
	// instance lock, no config read, no shell, no event loop.
	if isDesktopVersionRequest(args) {
		fmt.Fprintln(stdout, nativeBuildIdentityText())
		return 0
	}
	mygo.App.SetName("pi-switch")
	locked, err := validateDesktopArgsBeforeLock(args, desktopRequestSingleInstanceLock)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if !locked {
		return 0
	}
	shell, err := prepareDesktopShell(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	mygo.App.SetMenu(shell.applicationMenu())
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		shell.showWindow()
	})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		shell.exiting = true
		shell.tasks.close()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if shell.tray != nil {
			shell.tray.Destroy()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			shell.showWindow()
		}
	})
	mygo.App.WhenReady(shell.start)
	if err := desktopRunApp(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// isDesktopVersionRequest accepts exactly the documented spelling; aliases are
// not added here, so unknown flags keep their current startup behaviour.
func isDesktopVersionRequest(args []string) bool {
	return len(args) == 1 && args[0] == "--version"
}

func validateDesktopArgsBeforeLock(args []string, requestLock func() bool) (bool, error) {
	if err := validateDesktopArgs(args); err != nil {
		return false, err
	}
	return requestLock(), nil
}

func validateDesktopArgs(args []string) error {
	for _, arg := range args {
		if arg == "--web" {
			return errors.New("--web is no longer supported; Desktop always uses the Native GUI")
		}
	}
	return nil
}

func prepareDesktopShell(args []string) (*desktopShell, error) {
	if err := validateDesktopArgs(args); err != nil {
		return nil, err
	}
	shell := &desktopShell{startMinimized: startsMinimized(args), proxy: nativeProxyController{message: "Checking proxy status…"}}
	shell.complexPreview = newNativeComplexPreview()
	complex := shell.complexPreview
	gatewayState := &complex.nativeGatewayState
	gatewayState.refreshGateway = func(selections []domaingateway.GatewaySelection) { gatewayState.refresh(shell, selections) }
	gatewayState.publishGateway = func(selections []domaingateway.GatewaySelection) { gatewayState.publishSelection(shell, selections) }
	complex.nativeJSONState.publishGatewayDraft = func(raw string) { gatewayState.publishDraft(shell, &complex.nativeJSONState, raw) }
	complex.nativePackagesState.runPackageTask = func(task func() (string, error)) { complex.nativePackagesState.runTask(shell, task) }
	complex.nativeStatsState.refreshStats = func(requestPage, conversationPage int, statsFilters nativeStatsFilters, sessionsFilters nativeSessionsFilters) {
		complex.nativeStatsState.refresh(shell, &complex.nativeSessionsState, requestPage, conversationPage, statsFilters, sessionsFilters)
	}
	complex.nativeStatsState.exportStats = func(format string) { complex.nativeStatsState.export(shell, format) }
	complex.nativeSessionsState.refreshConversationRequests = func(id string, page int) {
		complex.nativeSessionsState.refreshRequests(shell, id, page)
	}
	return shell, nil
}

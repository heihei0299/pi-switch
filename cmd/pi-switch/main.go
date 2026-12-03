package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/heihei0299/pi-switch/internal/application"
	"github.com/heihei0299/pi-switch/internal/bootstrap"
	"github.com/heihei0299/pi-switch/internal/config"
	domainconfig "github.com/heihei0299/pi-switch/internal/domain/config"
	"github.com/heihei0299/pi-switch/internal/protocol"
	"github.com/heihei0299/pi-switch/internal/server"
	"github.com/heihei0299/pi-switch/internal/tui"
	gatewayusecase "github.com/heihei0299/pi-switch/internal/usecase/gateway"
	packageusecase "github.com/heihei0299/pi-switch/internal/usecase/packages"
	providerusecase "github.com/heihei0299/pi-switch/internal/usecase/providers"
	"github.com/heihei0299/pi-switch/internal/usecase/proxycontrol"
)

var (
	// Version is the single source of truth in package.json and is injected
	// at build time via ldflags. The remaining fields make a binary auditable
	// without relying on a package manager or an external build manifest.
	version     = "dev"
	buildTime   = "unknown"
	buildCommit = "unknown"
	buildTarget = "unknown"
	buildDirty  = "unknown"
)

func init() {
	server.Version = version
	server.BuildTime = buildTime
	server.BuildCommit = buildCommit
	server.BuildTarget = buildTarget
	server.BuildDirty = buildDirty
}

func printHelp() {
	fmt.Printf(`pi-switch %s — Lightweight profile switcher for pi (Go rewrite)

Usage:
  pi-switch [command] [options]

Commands:
  proxy     Start proxy server (gateway) — proxy start/stop/status [--host HOST] [--port PORT] [--daemon] [--generate-password]
  webui     Start management API (legacy command name) — webui start/stop/status [--host HOST] [--port PORT] [--daemon] [--generate-password]
  tui       Terminal UI (bubbletea) — profile list/switch, gateway status, stats
  provider  Manage suppliers — list | show <name> | add <name> [--preset P] [--api-key K] [--base-url U] [--models M1,M2] | duplicate <name> --as <new> | test <name> | fetch-models <name> [--channel C] | expose <name> <model-id>... [--channel C] | use <name> | delete <name> (aliases: ls, rm, remove)
  package   Package management — list | add <spec> [--disabled] | import | show <id> | delete <id>
  ccs       cc-switch — list (import is not implemented)
  presets   List presets — presets [list] | presets show <id>
  gateway   Gateway — gateway publish | gateway status | gateway preview
  stats     Not implemented — request stats are available from GET /api/stats
  config    Config — config show | config validate | config path
  doctor    Run diagnostics
  build-info Show embedded build identity as JSON
  help      Show help

Options:
  -h, --help     Show help
  -v, --version  Show version
  --build-info   Show embedded build identity
  --host <host>  Host to bind (proxy/webui)
  --port <port>  Port to bind

Examples:
  pi-switch proxy start --daemon
  pi-switch webui start --daemon
  pi-switch tui
  pi-switch provider list
  pi-switch package list
  pi-switch ccs list
  pi-switch doctor

`, version)
}

func printBuildInfo() {
	payload := map[string]string{
		"version":   version,
		"buildTime": buildTime,
		"commit":    buildCommit,
		"target":    buildTarget,
		"dirty":     buildDirty,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build-info: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(encoded))
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		printHelp()
		os.Exit(0)
	}
	switch args[0] {
	case "--", "-h", "--help", "help":
		printHelp()
		os.Exit(0)
	case "-v", "--version", "version":
		fmt.Println(version)
		os.Exit(0)
	case "proxy":
		os.Exit(handleProxy(args[1:]))
	case "webui":
		os.Exit(handleWebUI(args[1:]))
	case "tui":
		if len(args) > 1 && (args[1] == "-h" || args[1] == "--help") {
			fmt.Println("Usage: pi-switch tui  — launch bubbletea TUI (profile switch, gateway publish, stats)")
			os.Exit(0)
		}
		if err := tui.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "tui: %v\n", err)
			os.Exit(1)
		}
	case "provider", "providers":
		os.Exit(handleProvider(args[1:]))
	case "package", "packages":
		os.Exit(handlePackage(args[1:]))
	case "ccs", "ccswitch", "cc-switch":
		os.Exit(handleCcs(args[1:]))
	case "presets", "preset":
		os.Exit(handlePresets(args[1:]))
	case "gateway":
		handleGatewayCLI(args[1:])
	case "stats":
		os.Exit(handleStatsCLI())
	case "config":
		os.Exit(handleConfigCLI(args[1:]))
	case "doctor":
		os.Exit(handleDoctor())
	case "--build-info", "build-info":
		printBuildInfo()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
		printHelp()
		os.Exit(1)
	}
}

// parseHostPort reads the bind flags for `proxy start` / `webui start`.
//
// Anything it does not recognise is an error: the loop used to drop unknown
// arguments without a word, so `proxy start --fro` (or a misspelled value flag)
// silently started the default listener, and `proxy start --help` started a
// foreground proxy instead of printing usage.
func parseHostPort(args []string, defHost string, defPort int) (string, int, bool, error) {
	host := defHost
	port := defPort
	daemonFlag := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host":
			if i+1 >= len(args) {
				return "", 0, false, fmt.Errorf("--host requires a value")
			}
			host = args[i+1]
			i++
		case "--port":
			if i+1 >= len(args) {
				return "", 0, false, fmt.Errorf("--port requires a value")
			}
			p, err := strconv.Atoi(args[i+1])
			if err != nil {
				return "", 0, false, fmt.Errorf("invalid port %q", args[i+1])
			}
			if err := domainconfig.ValidatePort(p); err != nil {
				return "", 0, false, err
			}
			port = p
			i++
		case "--daemon":
			daemonFlag = true
		case "--generate-password":
			// Read from os.Args by mustResolveBindAuth, so nothing to do here.
		default:
			return "", 0, false, fmt.Errorf("unknown argument %q", args[i])
		}
	}
	return host, port, daemonFlag, domainconfig.ValidatePort(port)
}

// proxyBindDefaults resolves the bind address `proxy start` uses when neither
// --host nor --port is passed: settings.proxy from the config at
// PI_SWITCH_CONFIG, with 127.0.0.1:43112 for a zero field or an unreadable file.
// The proxy used to hardcode that address, so a configured port was ignored
// until the same port was passed again on the command line.
func proxyBindDefaults() (string, int) {
	const (
		fallbackHost = "127.0.0.1"
		fallbackPort = 43112
	)
	cfgPath := config.ResolvePath()
	cfg, _, err := bootstrap.LoadConfig(cfgPath)
	if err != nil {
		// The bind address must not depend on the config being healthy; say why
		// the fallback was used instead of reading a port that may have moved.
		fmt.Fprintf(os.Stderr, "proxy: config %s unreadable (%v); using %s:%d\n", cfgPath, err, fallbackHost, fallbackPort)
		return fallbackHost, fallbackPort
	}
	host := strings.TrimSpace(cfg.Settings.Proxy.Host)
	if host == "" {
		host = fallbackHost
	}
	port := cfg.Settings.Proxy.Port
	if port == 0 {
		port = fallbackPort
	}
	return host, port
}

// resolveProxyBind is the bind decision `proxy start` makes: configured
// defaults, overridden by whichever flags are present.
func resolveProxyBind(args []string) (string, int, bool, error) {
	defHost, defPort := proxyBindDefaults()
	return parseHostPort(args, defHost, defPort)
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

func hasGeneratePasswordFlag(args []string) bool {
	for _, a := range args {
		if a == "--generate-password" {
			return true
		}
	}
	return false
}

// startWebUI is the single launch path for the management server. The direct
// run and the daemon child both arrive here, so the bind-address guard cannot
// be bypassed by spawning.
func startWebUI(host string, port int) {
	r := server.NewMgmtAPIRouterWithAuth(mustResolveBindAuth(host))
	server.ImportLegacyOnStartup()
	addr := host + ":" + strconv.Itoa(port)
	fmt.Printf("Management API server listening on http://%s\n", addr)
	if err := r.Run(addr); err != nil {
		fmt.Fprintf(os.Stderr, "webui: %v\n", err)
		os.Exit(1)
	}
}

// resolveBindAuth applies the bind-address guard for a listener about to start.
// Both the direct run and the daemon spawn call it, so an exposed proxy cannot
// start without a credential and the parent reports the same verdict the child
// will reach.
func mustResolveBindAuth(host string) server.MgmtAuthOptions {
	auth, err := server.ResolveAuthOptions(host, hasGeneratePasswordFlag(os.Args), func(msg string) {
		fmt.Println(msg)
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	return auth
}

// startProxy is the single launch path for the proxy.
func startProxy(host string, port int) {
	r := server.NewProxyRouterWithAuth(mustResolveBindAuth(host))
	server.ImportLegacyOnStartup()
	addr := host + ":" + strconv.Itoa(port)
	fmt.Printf("Proxy server listening on http://%s\n", addr)
	if err := r.Run(addr); err != nil {
		fmt.Fprintf(os.Stderr, "proxy: %v\n", err)
		os.Exit(1)
	}
}

func startWebUIMode(host string, port int, isDaemon bool) int {
	if isDaemon {
		// Resolve before spawning so an exposed bind without credentials fails
		// here, and so a generated password already exists for the child.
		mustResolveBindAuth(host)
		res, err := newDaemonControl().Start(proxycontrol.WebUI, host, uint16(port))
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		// Start is idempotent: a daemon bound elsewhere answers instead of
		// moving. Reporting success for the requested port would claim a
		// listener that does not exist, so fail and leave the daemon alone.
		if res.Running && daemonBindingDiffers(res, host, port) {
			fmt.Fprintf(os.Stderr, "webui is already running at %s, not the requested %s; stop it first with \"pi-switch webui stop\", then start again with --port %d\n",
				daemonBinding(res), net.JoinHostPort(host, strconv.Itoa(port)), port)
			return 1
		}
		fmt.Println(res.Message)
		return 0
	}
	startWebUI(host, port)
	return 0
}

// daemonBindingDiffers compares the address the daemon reports with the one
// just requested. A result without host/port cannot be compared, so it keeps
// the previous success behaviour rather than guessing.
func daemonBindingDiffers(res proxycontrol.Result, host string, port int) bool {
	if res.Host == nil || res.Port == nil {
		return false
	}
	return *res.Host != host || int(*res.Port) != port
}

func daemonBinding(res proxycontrol.Result) string {
	if res.Host == nil || res.Port == nil {
		return "an unreported address"
	}
	return net.JoinHostPort(*res.Host, strconv.Itoa(int(*res.Port)))
}

// daemonControl is the process-control boundary: tests replace newDaemonControl
// to observe what the CLI asked for without spawning a real daemon.
type daemonControl interface {
	Start(proxycontrol.Target, string, uint16) (proxycontrol.Result, error)
	Stop(proxycontrol.Target) (proxycontrol.Result, error)
	Status(proxycontrol.Target) (proxycontrol.Result, error)
}

var newDaemonControl = func() daemonControl { return bootstrap.NewProxyControlService() }

func printProxyUsage() {
	fmt.Print(`Usage: pi-switch proxy [start|stop|status] [--host HOST] [--port PORT] [--daemon] [--generate-password]

start    Run the proxy in the foreground; --daemon starts the managed background
         process instead. Without --host/--port it binds settings.proxy.host and
         settings.proxy.port from the config, falling back to 127.0.0.1:43112.
stop     Stop the managed background process.
status   Report whether the managed background process is running.
`)
}

// handleProxy returns its exit code so the help and argument-error paths are
// testable in process; starting the server itself still blocks or exits.
func handleProxy(args []string) int {
	if len(args) == 0 {
		args = []string{"start"}
	}
	// -h/--help wins over every position, including `start --help`, and must not
	// read the config or open a listener.
	if wantsHelp(args) {
		printProxyUsage()
		return 0
	}
	sub := args[0]
	rest := []string{}
	if len(args) > 1 {
		rest = args[1:]
	}
	switch sub {
	case "help":
		printProxyUsage()
		return 0
	case "start":
		return runProxyStart(rest)
	case "stop":
		return stopDaemon(proxycontrol.Proxy)
	case "status":
		res, _ := bootstrap.NewProxyControlService().Status(proxycontrol.Proxy)
		fmt.Println(res.Message)
		if !res.Running {
			return 1
		}
		return 0
	default:
		// treat as start with flags directly: pi-switch proxy --daemon etc
		return runProxyStart(args)
	}
}

func runProxyStart(args []string) int {
	host, port, isDaemon, err := resolveProxyBind(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if isDaemon {
		mustResolveBindAuth(host)
		res, err := bootstrap.NewProxyControlService().Start(proxycontrol.Proxy, host, uint16(port))
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		fmt.Println(res.Message)
		// hint for multi-instance
		if res.Running {
			fmt.Println("hint: multi-instance check via `ss -tlnp | grep :" + strconv.Itoa(port) + "` if needed")
		}
		return 0
	}
	startProxy(host, port)
	return 0
}

func handleWebUI(args []string) int {
	if len(args) == 0 {
		args = []string{"start"}
	}
	// The shared flag parser refuses unknown arguments, so help has to be read
	// before it: `webui start --help` used to be dropped and start the server.
	if wantsHelp(args) {
		fmt.Println("Usage: pi-switch webui [start|stop|status] [--host HOST] [--port PORT] [--daemon] [--generate-password]")
		return 0
	}
	sub := args[0]
	rest := []string{}
	if len(args) > 1 {
		rest = args[1:]
	}
	switch sub {
	case "-h", "--help", "help":
		fmt.Println("Usage: pi-switch webui [start|stop|status] [--host HOST] [--port PORT] [--daemon] [--generate-password]")
		return 0
	case "start":
		host, port, isDaemon, err := parseHostPort(rest, "127.0.0.1", 43110)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return startWebUIMode(host, port, isDaemon)
	case "stop":
		return stopDaemon(proxycontrol.WebUI)
	case "status":
		res, _ := bootstrap.NewProxyControlService().Status(proxycontrol.WebUI)
		fmt.Println(res.Message)
		if !res.Running {
			return 1
		}
	default:
		host, port, isDaemon, err := parseHostPort(args, "127.0.0.1", 43110)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return startWebUIMode(host, port, isDaemon)
	}
	return 0
}

func stopDaemon(service proxycontrol.Target) int {
	res, err := bootstrap.NewProxyControlService().Stop(service)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(res.Message)
	return 0
}

// providerAddFlags carries the knobs `provider add` accepts. Values are taken
// from flags rather than an interactive picker so the command stays scriptable.
type providerAddFlags struct {
	preset  string
	apiKey  string
	baseURL string
	api     string
	models  []string
}

// modelEntries turns CLI model ids into the config shape; context/maxTokens are
// left to the catalog enricher (as in Native and API Gateway drafts).
func modelEntries(ids []string) []config.ModelEntry {
	out := make([]config.ModelEntry, 0, len(ids))
	for _, id := range ids {
		out = append(out, config.ModelEntry{ID: id})
	}
	return out
}

// scanSubcommandFlags splits one provider subcommand's arguments into positional
// values and `--flag value` pairs.
//
// Unknown flags, flags without a value and repeated flags are all refused: the
// three subcommands that need this used to hand-roll the loop with three
// different levels of strictness, so a typo could become a model id or be
// dropped without a word.
func scanSubcommandFlags(sub string, args []string, allowed ...string) ([]string, map[string]string, error) {
	known := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		known[a] = true
	}
	var positional []string
	flags := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		if !known[a] {
			return nil, nil, fmt.Errorf("%s: unknown flag %q", sub, a)
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("%s: %s requires a value", sub, a)
		}
		if _, dup := flags[a]; dup {
			return nil, nil, fmt.Errorf("%s: %s given more than once", sub, a)
		}
		flags[a] = args[i+1]
		i++
	}
	return positional, flags, nil
}

// parseProviderAddArgs expects exactly one positional name; unknown flags are
// rejected rather than ignored, so a typo cannot create an unintended profile.
func parseProviderAddArgs(args []string) (string, providerAddFlags, error) {
	flags := providerAddFlags{api: protocol.OpenAIResponses}
	name := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		takeValue := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("provider add: %s requires a value", a)
			}
			i++
			return args[i], nil
		}
		switch a {
		case "--preset":
			v, err := takeValue()
			if err != nil {
				return "", flags, err
			}
			flags.preset = v
		case "--api-key":
			v, err := takeValue()
			if err != nil {
				return "", flags, err
			}
			flags.apiKey = v
		case "--base-url":
			v, err := takeValue()
			if err != nil {
				return "", flags, err
			}
			flags.baseURL = v
		case "--api":
			v, err := takeValue()
			if err != nil {
				return "", flags, err
			}
			flags.api = v
		case "--models":
			v, err := takeValue()
			if err != nil {
				return "", flags, err
			}
			for _, id := range strings.Split(v, ",") {
				if id = strings.TrimSpace(id); id != "" {
					flags.models = append(flags.models, id)
				}
			}
		default:
			if strings.HasPrefix(a, "-") {
				return "", flags, fmt.Errorf("provider add: unknown flag %q", a)
			}
			if name != "" {
				return "", flags, fmt.Errorf("provider add takes one name, got %q and %q", name, a)
			}
			name = a
		}
	}
	if strings.TrimSpace(name) == "" {
		return "", flags, fmt.Errorf("provider add <name> required")
	}
	return name, flags, nil
}

func handleProvider(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(`Usage: pi-switch provider <list|show|add|duplicate|test|fetch-models|expose|use|delete> [name]
  aliases        ls = list, rm = remove = delete
  add            <name> [--preset P] [--api-key K] [--base-url U] [--api M] [--models M1,M2]
  duplicate      <name> --as <new>
  test           <name>
  fetch-models   <name> [--channel C]   (with --channel: enrich and merge into that channel)
  expose         <name> <model-id>... [--channel C]   (--channel required for a multi-channel profile)

`)
		return 0
	}
	cfgPath := config.ResolvePath()
	cfg, _, err := bootstrap.LoadConfig(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	switch args[0] {
	case "list", "ls":
		if len(cfg.Profiles) == 0 {
			fmt.Println("No profiles.")
			return 0
		}
		names := make([]string, 0, len(cfg.Profiles))
		for name := range cfg.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			mark := " "
			if cfg.Current != nil && *cfg.Current == name {
				mark = "*"
			}
			fmt.Printf("%s %s\n", mark, name)
		}
	case "add":
		// 与服务端 POST /api/profiles 共用 CreateProfile，校验与落盘只有一份实现。
		name, flags, err := parseProviderAddArgs(args[1:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		prof := config.ProviderProfile{API: flags.api, BaseURL: flags.baseURL, APIKey: flags.apiKey}
		if flags.preset != "" {
			prof.Preset = &flags.preset
		}
		// 顶层 baseUrl 不构成可路由的渠道：路由与 expose 都以 upstreams[] 为单位。
		// 给了 --base-url 就同时建一个名为 main 的渠道，使新增的供应商立刻可用
		// （fetch-models/expose 都需要渠道）。
		if flags.baseURL != "" {
			channel := "main"
			prof.Upstreams = []config.Upstream{{
				Name:          &channel,
				API:           flags.api,
				BaseURL:       flags.baseURL,
				APIKey:        flags.apiKey,
				Models:        modelEntries(flags.models),
				ExposedModels: []string{},
			}}
		}
		if _, err := bootstrap.NewProviderService(cfgPath).CreateLegacy(context.Background(), name, prof); err != nil {
			fmt.Fprintf(os.Stderr, "provider add failed: %v\n", err)
			return 1
		}
		fmt.Printf("Added %s\n", name)
	case "duplicate":
		positional, flags, err := scanSubcommandFlags("provider duplicate", args[1:], "--as")
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		if len(positional) != 1 || flags["--as"] == "" {
			fmt.Fprintln(os.Stderr, "provider duplicate <name> --as <new> required")
			return 1
		}
		src, as := positional[0], flags["--as"]
		if _, err := bootstrap.NewProviderService(cfgPath).DuplicateLegacy(context.Background(), src, as); err != nil {
			var persistence *providerusecase.PersistenceError
			if errors.As(err, &persistence) {
				err = fmt.Errorf("failed to save config: %w", persistence.Err)
			}
			fmt.Fprintf(os.Stderr, "provider duplicate failed: %v\n", err)
			return 1
		}
		fmt.Printf("Duplicated %s as %s\n", src, as)
	case "test":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "provider test <name> required")
			return 1
		}
		prof, ok := cfg.Profiles[args[1]]
		if !ok {
			fmt.Fprintf(os.Stderr, "unknown profile %q\n", args[1])
			return 1
		}
		success, message, ms := application.TestProviderUpstream(prof)
		if !success {
			fmt.Fprintf(os.Stderr, "provider test %s: %s (%dms)\n", args[1], message, ms)
			return 1
		}
		fmt.Printf("%s: %s (%dms)\n", args[1], message, ms)
	case "fetch-models":
		positional, flags, err := scanSubcommandFlags("provider fetch-models", args[1:], "--channel")
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		if len(positional) != 1 {
			fmt.Fprintln(os.Stderr, "provider fetch-models <name> [--channel <channel>] required")
			return 1
		}
		name := positional[0]
		prof, ok := cfg.Profiles[name]
		if !ok {
			fmt.Fprintf(os.Stderr, "unknown profile %q\n", name)
			return 1
		}
		// --channel 走渠道定向拉取（enrich 后合并入该渠道并落盘），与 handler 同一实现；
		// 不给渠道时保持只读列出，不写盘。
		if channel := flags["--channel"]; channel != "" {
			ids, counts, err := application.FetchChannelModels(context.Background(), cfgPath, name, channel)
			if err != nil {
				if errors.Is(err, providerusecase.ErrProfileNotFound) {
					err = fmt.Errorf("profile %q not found", name)
				}
				var persistence *providerusecase.PersistenceError
				if errors.As(err, &persistence) {
					err = fmt.Errorf("failed to save config: %w", persistence.Err)
				}
				fmt.Fprintf(os.Stderr, "provider fetch-models %s: %v\n", name, err)
				return 1
			}
			b, _ := json.Marshal(map[string]interface{}{
				"models": ids,
				"enrich": map[string]interface{}{"enriched": counts.Enriched, "skipped": counts.Skipped, "failed": counts.Failed},
			})
			fmt.Println(string(b))
			return 0
		}
		ids, lastErr := application.FetchProviderModelIDs(prof)
		if lastErr != "" {
			fmt.Fprintf(os.Stderr, "provider fetch-models %s: %s\n", name, lastErr)
			return 1
		}
		b, _ := json.Marshal(map[string]interface{}{"models": ids})
		fmt.Println(string(b))
	case "expose":
		positional, flags, err := scanSubcommandFlags("provider expose", args[1:], "--channel")
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		// 至少一个 model id：`expose <name>` 曾把该渠道的 exposedModels 清空却报成功。
		if len(positional) < 2 {
			fmt.Fprintln(os.Stderr, "provider expose <name> <model-id>... [--channel <channel>] required")
			return 1
		}
		name, ids := positional[0], positional[1:]
		channel := flags["--channel"]
		prof, ok := cfg.Profiles[name]
		if !ok {
			fmt.Fprintf(os.Stderr, "unknown profile %q\n", name)
			return 1
		}
		switch {
		case channel != "":
			// 显式指定，交给核心校验渠道是否存在。
		case len(prof.Upstreams) == 1:
			// 单渠道 profile 无需显式指定，按唯一渠道推断。
			channel = prof.ChannelName(0)
		case len(prof.Upstreams) == 0:
			// 顶层 baseUrl 不构成渠道；旧形状的 profile 一个渠道都没有，
			// 不能告诉用户"渠道太多"。
			fmt.Fprintf(os.Stderr, "provider expose: profile %q has no channels; add one with a baseUrl before exposing\n", name)
			return 1
		default:
			fmt.Fprintln(os.Stderr, "provider expose: --channel <channel> required (profile has multiple channels)")
			return 1
		}
		if err := bootstrap.NewProviderService(cfgPath).SetExposedModelsLegacy(context.Background(), name, channel, ids); err != nil {
			if errors.Is(err, providerusecase.ErrProfileNotFound) {
				err = fmt.Errorf("profile %q not found", name)
			}
			var persistence *providerusecase.PersistenceError
			if errors.As(err, &persistence) {
				err = fmt.Errorf("failed to save config: %w", persistence.Err)
			}
			fmt.Fprintf(os.Stderr, "provider expose failed: %v\n", err)
			return 1
		}
		fmt.Printf("Exposed %d model(s) on %s/%s\n", len(ids), name, channel)
	case "show":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "provider show <name> required")
			return 1
		}
		prof, ok := cfg.Profiles[args[1]]
		if !ok {
			fmt.Fprintf(os.Stderr, "unknown profile %q\n", args[1])
			return 1
		}
		b, err := providerShowJSON(prof)
		if err != nil {
			fmt.Fprintf(os.Stderr, "provider show: %v\n", err)
			return 1
		}
		fmt.Println(string(b))
	case "use":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "provider use <name> required")
			return 1
		}
		name := args[1]
		_, err := bootstrap.NewProviderService(cfgPath).SelectLegacy(context.Background(), name)
		if errors.Is(err, providerusecase.ErrProfileNotFound) {
			fmt.Fprintf(os.Stderr, "unknown profile %q\n", name)
			return 1
		} else if err != nil {
			fmt.Fprintf(os.Stderr, "provider use failed to save config: %v\n", err)
			return 1
		}
		fmt.Printf("Switched to %s\n", name)
	case "delete", "remove", "rm":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "provider delete <name> required")
			return 1
		}
		name := args[1]
		if _, err := bootstrap.NewProviderService(cfgPath).DeleteIfPresentLegacy(context.Background(), name); err != nil {
			fmt.Fprintf(os.Stderr, "provider delete failed to save config: %v\n", err)
			return 1
		}
		fmt.Printf("Deleted %s\n", name)
	default:
		fmt.Fprintf(os.Stderr, "unknown provider subcommand %q\n", args[0])
		return 1
	}
	return 0
}

// handlePackage reports failures by returning a non-zero exit code instead of
// printing a success payload, so scripts reading stdout cannot mistake a no-op
// for a completed operation.
func handlePackage(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: pi-switch package <list|add|import|show|delete> [args]")
		fmt.Println("  add <spec> [--disabled]   spec is one token, e.g. npm:@scope/pkg or ./local-dir")
		return 0
	}
	switch args[0] {
	case "list", "ls":
		packages, err := bootstrap.NewPackagesService().ListInstalled()
		if err != nil {
			fmt.Fprintf(os.Stderr, "package list failed: %v\n", err)
			return 1
		}
		b, _ := json.Marshal(struct {
			Packages []packageusecase.PackageDTO `json:"packages"`
		}{Packages: packages})
		fmt.Println(string(b))
	case "add":
		enabled := true
		var positionals []string
		for _, a := range args[1:] {
			if a == "--disabled" || a == "--no-enabled" {
				enabled = false
				continue
			}
			positionals = append(positionals, a)
		}
		if len(positionals) == 0 {
			fmt.Fprintln(os.Stderr, "package add <spec> required")
			return 1
		}
		// Discarding extra arguments silently would persist a record that does
		// not match what the operator asked for.
		if len(positionals) > 1 {
			fmt.Fprintf(os.Stderr, "package add takes one spec, got %d (%q); a spec is a single token such as npm:pkg or ./dir\n", len(positionals), positionals)
			return 1
		}
		spec := positionals[0]
		if err := bootstrap.NewPackagesService().Add(packageusecase.AddCommand{Spec: spec, Enabled: enabled}); err != nil {
			fmt.Fprintf(os.Stderr, "package add failed: %v\n", err)
			return 1
		}
		fmt.Printf("{\"ok\":true,\"id\":%q}\n", strings.TrimSpace(spec))
	case "sync":
		// Importing pi packages is the only real sync this CLI has; do not
		// report success for a mode that does nothing.
		fmt.Fprintln(os.Stderr, `package sync is not implemented; use "pi-switch package import" to sync packages from the pi agent directory`)
		return 2
	case "import":
		result, err := bootstrap.NewPackagesService().ImportPiPackages()
		if err != nil {
			fmt.Fprintf(os.Stderr, "package import failed: %v\n", err)
			return 1
		}
		b, _ := json.Marshal(result)
		fmt.Println(string(b))
	case "show":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "package show <id> required")
			return 1
		}
		pkg, err := bootstrap.NewPackagesService().GetInstalled(args[1])
		if err != nil {
			if errors.Is(err, packageusecase.ErrPackageNotFound) {
				fmt.Fprintf(os.Stderr, "package %q not found\n", args[1])
				return 1
			}
			fmt.Fprintf(os.Stderr, "package show failed: %v\n", err)
			return 1
		}
		b, _ := json.MarshalIndent(pkg, "", "  ")
		fmt.Println(string(b))
	case "delete", "remove", "rm":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "package delete <id> required")
			return 1
		}
		if err := bootstrap.NewPackagesService().DeleteInstalled(args[1]); err != nil {
			if errors.Is(err, packageusecase.ErrPackageNotFound) {
				fmt.Fprintf(os.Stderr, "package %q not found\n", args[1])
				return 1
			}
			fmt.Fprintf(os.Stderr, "package delete failed: %v\n", err)
			return 1
		}
		fmt.Printf("{\"ok\":true,\"id\":%q}\n", args[1])
	default:
		fmt.Fprintf(os.Stderr, "unknown package subcommand %q\n", args[0])
		return 1
	}
	return 0
}

func handleCcs(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: pi-switch ccs <list|import> [options]")
		return 0
	}
	switch args[0] {
	case "list", "ls":
		// No CCS provider store exists, so the empty list is the real answer and
		// claims nothing happened.
		fmt.Println(`{"providers":[]}`)
	case "import":
		// Claiming "imported" without importing anything is the defect this
		// ticket removes; say so and fail instead.
		fmt.Fprintln(os.Stderr, `ccs import is not implemented: pi-switch can read neither the ccs configuration nor its provider store`)
		return 2
	default:
		fmt.Fprintf(os.Stderr, "unknown ccs subcommand %q\n", args[0])
		return 1
	}
	return 0
}

func handlePresets(args []string) int {
	var id string
	if len(args) > 0 {
		id = args[0]
	}
	switch id {
	case "-h", "--help", "list", "ls":
		// `presets list` is the documented spelling; treat it as the no-arg form.
		id = ""
	case "show":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "preset show <id> required")
			return 1
		}
		id = args[1]
	}
	presets := server.ProviderPresets()
	if id == "" {
		b, _ := json.Marshal(presets)
		fmt.Println(string(b))
		return 0
	}
	for _, p := range presets {
		if p["id"] == id {
			b, _ := json.MarshalIndent(p, "", "  ")
			fmt.Println(string(b))
			return 0
		}
	}
	fmt.Fprintf(os.Stderr, "unknown preset %q\n", id)
	return 1
}

func handleStatsCLI() int {
	fmt.Fprintln(os.Stderr, `stats is not implemented in the CLI; use the Desktop Stats & Sessions page or GET /api/stats while "pi-switch webui start" is running`)
	return 2
}

// handleDoctor probes real state. It exits non-zero only for conditions that are
// genuinely broken (unreadable config, unusable database, an exposed management
// API with no password); a missing config or a stopped daemon is reported as a
// fact, not a failure.
func handleDoctor() int {
	cfgPath := config.ResolvePath()
	problems := 0

	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		fmt.Printf("config: %s (not created yet)\n", cfgPath)
	} else if cfg, source, err := bootstrap.LoadConfig(cfgPath); err != nil {
		// Strict reading: a corrupt or unreadable config is a real problem, not a
		// default config that happens to look healthy.
		fmt.Printf("config: %s unreadable: %v\n", cfgPath, err)
		problems++
	} else {
		fmt.Printf("config: %s (%d profiles, %s)\n", cfgPath, len(cfg.Profiles), source)
	}

	dbPath := bootstrap.PiSwitchDBPath()
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Printf("database: %s (not created yet)\n", dbPath)
	} else if db, err := sql.Open("sqlite", dbPath); err != nil {
		fmt.Printf("database: %s unreadable: %v\n", dbPath, err)
		problems++
	} else {
		err = db.Ping()
		_ = db.Close()
		if err != nil {
			fmt.Printf("database: %s unreadable: %v\n", dbPath, err)
			problems++
		} else {
			fmt.Printf("database: %s readable\n", dbPath)
		}
	}

	proxyRes, _ := bootstrap.NewProxyControlService().Status(proxycontrol.Proxy)
	fmt.Printf("proxy daemon: %s\n", daemonSummary(proxyRes))
	// An already-running listener bound beyond loopback without a password is a
	// real exposure; anything else is just a fact to report.
	webRes, _ := bootstrap.NewProxyControlService().Status(proxycontrol.WebUI)
	if webRes.Running && !server.IsLoopback(derefString(webRes.Host)) && server.WebUIPasswordConfigured() == "" {
		fmt.Printf("webui daemon: running on %s with no password, so the management API is exposed\n", derefString(webRes.Host))
		problems++
	} else {
		fmt.Printf("webui daemon: %s\n", daemonSummary(webRes))
	}

	cap := server.ProxyBodyLimit()
	fmt.Printf("proxy body cap: %d bytes\n", cap)
	if raw := os.Getenv("PI_SWITCH_MAX_BODY_BYTES"); raw != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err != nil || n <= 0 {
			fmt.Printf("proxy body cap: PI_SWITCH_MAX_BODY_BYTES=%q is not a positive integer, so the default is in effect\n", raw)
		}
	}

	if problems > 0 {
		fmt.Fprintf(os.Stderr, "doctor: %d problem(s) found\n", problems)
		return 1
	}
	fmt.Println("doctor: ok")
	return 0
}

// daemonSummary reports the daemon state without printing pointer addresses and
// without discarding the explanation Status computed (it returns Running=false
// with a reason when the process is alive but its port does not answer).
func daemonSummary(res proxycontrol.Result) string {
	if !res.Running {
		if res.Message != "" {
			return "not running: " + res.Message
		}
		return "not running"
	}
	if res.Pid != nil {
		return fmt.Sprintf("running (pid %d)", *res.Pid)
	}
	return "running"
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func handleGatewayCLI(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: pi-switch gateway <publish|status|preview>")
		os.Exit(0)
	}
	switch args[0] {
	case "publish", "apply", "preview":
		service := bootstrap.NewGatewayService()
		preview, err := service.PreviewGenerated(context.Background())
		if err != nil {
			var configError *gatewayusecase.ConfigReadError
			if errors.As(err, &configError) {
				fmt.Fprintln(os.Stderr, err)
			} else if args[0] == "preview" {
				fmt.Fprintf(os.Stderr, "gateway preview failed: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "gateway publish failed: %v\n", err)
			}
			os.Exit(1)
		}
		if args[0] == "preview" {
			b, _ := json.MarshalIndent(preview.Plan.Proposed, "", "  ")
			fmt.Println(string(b))
			return
		}
		if err := service.Publish(context.Background(), preview.Plan); err != nil {
			fmt.Fprintf(os.Stderr, "gateway publish failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("gateway published")
		if caveat := server.PublishedAuthCaveat(preview.ProxyHost, preview.Plan.Proposed); caveat != "" {
			fmt.Fprintln(os.Stderr, "warning: "+caveat)
		}
	default:
		cfg, _, err := bootstrap.LoadConfig(config.ResolvePath())
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if args[0] == "status" {
			fmt.Printf("Gateway @ %s:%d\n", cfg.Settings.Proxy.Host, cfg.Settings.Proxy.Port)
			return
		}
		fmt.Fprintf(os.Stderr, "unknown gateway subcommand %q\n", args[0])
		os.Exit(1)
	}
}

func handleConfigCLI(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: pi-switch config <show|validate|path>")
		return 0
	}
	cfgPath := config.ResolvePath()
	switch args[0] {
	case "path":
		fmt.Println(cfgPath)
	case "show":
		// The loader falls back to the built-in default when the file is absent,
		// so printing that would report a config that is not on disk.
		if _, statErr := os.Stat(cfgPath); errors.Is(statErr, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "config show: %s does not exist\n", cfgPath)
			return 1
		}
		cfg, _, err := bootstrap.LoadConfig(cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config show: %v\n", err)
			return 1
		}
		out, err := configShowJSON(cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config show: %v\n", err)
			return 1
		}
		fmt.Println(string(out))
	case "validate":
		// Strict reading now surfaces corruption directly, so the probe can rely
		// on the loader instead of validating the raw bytes itself.
		if _, statErr := os.Stat(cfgPath); errors.Is(statErr, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "config invalid: %s does not exist\n", cfgPath)
			return 1
		}
		cfg, _, err := bootstrap.LoadConfig(cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config invalid: %v\n", err)
			return 1
		}
		if len(cfg.Profiles) == 0 {
			fmt.Println("warning: no profiles")
		} else {
			fmt.Println("config valid")
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown config subcommand %q\n", args[0])
		return 1
	}
	return 0
}

// configShowJSON renders the config for `config show` with every credential
// replaced, so the command can be pasted into a ticket without leaking keys.
func configShowJSON(cfg domainconfig.PiSwitchConfig) ([]byte, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var doc interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return json.MarshalIndent(redactSecrets(doc), "", "  ")
}

// credentialKey matches JSON keys that name a credential. The name is lower
// cased and stripped of separators first, so apiKey, api_key and the header
// "X-API-Key" all match; the suffix test keeps maxTokens a numeric limit.
func credentialKey(key string) bool {
	k := normalizeCredentialKey(key)
	switch {
	case strings.HasSuffix(k, "apikey"),
		strings.HasSuffix(k, "password"),
		strings.HasSuffix(k, "passwd"),
		strings.HasSuffix(k, "secret"),
		strings.HasSuffix(k, "token"),
		strings.HasSuffix(k, "authorization"),
		strings.HasSuffix(k, "cookie"),
		strings.HasSuffix(k, "credential"):
		return true
	}
	return false
}

func normalizeCredentialKey(key string) string {
	return strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.ToLower(key))
}

// headerCredentialKey applies the looser name rules that only make sense for a
// header name or a query parameter: gateways carry the credential in vendor
// spellings such as Ocp-Apim-Subscription-Key or X-Secret-Key, which no fixed
// field suffix covers. Field names keep the strict rule, so a plain config key
// called "key" is not hidden.
func headerCredentialKey(key string) bool {
	if credentialKey(key) {
		return true
	}
	k := normalizeCredentialKey(key)
	switch {
	case strings.HasSuffix(k, "key"),
		strings.Contains(k, "auth"),
		strings.Contains(k, "subscription"),
		strings.Contains(k, "signature"),
		strings.Contains(k, "session"):
		return true
	}
	return false
}

// redactSecrets walks the marshaled tree instead of the typed config so a
// credential added anywhere (profile, upstream, header map) is covered.
func redactSecrets(v interface{}) interface{} {
	return redactNode(v, false)
}

// redactNode carries whether the current map is a headers map, because header
// names are judged with the looser rules above.
func redactNode(v interface{}, inHeaders bool) interface{} {
	switch node := v.(type) {
	case map[string]interface{}:
		for key, val := range node {
			credential := credentialKey(key)
			if inHeaders {
				credential = headerCredentialKey(key)
			}
			if val != nil && credential {
				node[key] = "***"
				continue
			}
			node[key] = redactNode(val, strings.EqualFold(key, "headers"))
		}
		return node
	case []interface{}:
		for i, item := range node {
			node[i] = redactNode(item, false)
		}
		return node
	case string:
		return redactSecretText(node)
	default:
		return v
	}
}

var pemPrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)

// redactSecretText covers credentials that ride inside a value instead of
// under a credential-shaped key: a PEM private key block, or a URL whose
// userinfo or query string carries a key/token/secret.
func redactSecretText(s string) string {
	if pemPrivateKeyBlock.MatchString(s) {
		return "***"
	}
	if redacted, ok := redactURLText(s); ok {
		return redacted
	}
	return s
}

// redactURLText rewrites only the credential parts of a URL, so the document
// still names its gateway and keeps non-credential parameters readable.
func redactURLText(s string) (string, bool) {
	schemeEnd := strings.Index(s, "://")
	if schemeEnd < 0 {
		return s, false
	}
	prefix, rest := s[:schemeEnd+3], s[schemeEnd+3:]
	authorityEnd := strings.IndexAny(rest, "/?#")
	authority, tail := rest, ""
	if authorityEnd >= 0 {
		authority, tail = rest[:authorityEnd], rest[authorityEnd:]
	}
	changed := false
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		if strings.Contains(authority[:at], ":") {
			authority = "***:***" + authority[at:]
		} else {
			authority = "***" + authority[at:]
		}
		changed = true
	}
	path, fragment := tail, ""
	if i := strings.Index(path, "#"); i >= 0 {
		path, fragment = path[:i], path[i:]
	}
	if i := strings.Index(path, "?"); i >= 0 {
		params := strings.Split(path[i+1:], "&")
		for j, param := range params {
			eq := strings.Index(param, "=")
			if eq < 0 {
				// A bare parameter carries no value, so there is nothing to mask
				// and its shape must not change.
				continue
			}
			name := param[:eq]
			if headerCredentialKey(name) {
				params[j] = name + "=***"
				changed = true
			}
		}
		path = path[:i+1] + strings.Join(params, "&")
	}
	if !changed {
		return s, false
	}
	return prefix + authority + path + fragment, true
}

// providerShowJSON renders `provider show` with credentials replaced. The walk
// happens on the marshaled profile because headers are a free-form map: a typed
// walk would only ever visit the fields this version knows about.
func providerShowJSON(prof domainconfig.ProviderProfile) ([]byte, error) {
	raw, err := json.Marshal(prof)
	if err != nil {
		return nil, err
	}
	var doc interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return json.MarshalIndent(redactSecrets(doc), "", "  ")
}

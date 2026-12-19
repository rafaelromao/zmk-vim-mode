// Command zmk-vim-mode keeps a ZMK keyboard's layers in sync with the editor's
// vim state. See PLAN.md at the repository root.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rafaelromao/zmk-vim-mode/internal/daemon"
	"github.com/rafaelromao/zmk-vim-mode/internal/doctor"
	"github.com/rafaelromao/zmk-vim-mode/internal/indicator"
	"github.com/rafaelromao/zmk-vim-mode/internal/install"
	"github.com/rafaelromao/zmk-vim-mode/internal/leds"
	"github.com/rafaelromao/zmk-vim-mode/internal/proto"
	"github.com/rafaelromao/zmk-vim-mode/internal/server"
	"github.com/rafaelromao/zmk-vim-mode/internal/state"
)

// Version is set by the Makefile via -ldflags.
var Version = "dev"

const usageText = `zmk-vim-mode — sync ZMK keyboard layers with the editor's vim state

Usage:
  zmk-vim-mode daemon [flags]           run the daemon (normally via systemd/launchd)
  zmk-vim-mode set <mode> [--ttl 30s] [--sticky] [--no-toggle]
                                        manual override: off|normal|insert|visual|cmdline|raw|legacy|auto
                                        (re-issuing the same mode toggles back to auto, unless --no-toggle)
  zmk-vim-mode status [--json|--bar]    show decision, frontmost app, clients, devices;
                                        --bar prints one JSON line for a status bar (Waybar-style)
  zmk-vim-mode devices                  list keyboards the daemon can write to
  zmk-vim-mode start | stop | restart   control the installed service (launchd on macOS, systemd on Linux);
                                        start and restart wait for the daemon, then list the keyboards
                                        and whether each is writable; stop lasts until the next login
  zmk-vim-mode install [--nvim] [--tmux] [--udev] [--vscode] [--obsidian] [--intellij] [--atspi]
                       [--hammerspoon] [--omarchy]
                                        install the user service; print editor/tmux snippets;
                                        --vscode writes settings.json and installs the extensions;
                                        --obsidian installs the plugin into your vaults;
                                        --intellij builds and installs the plugin for your JetBrains IDEs;
                                        --atspi makes the service follow focus inside VSCode;
                                        --hammerspoon installs the menu bar indicator (macOS);
                                        --omarchy installs the bar widget (Omarchy Quattro)
  zmk-vim-mode uninstall
  zmk-vim-mode atspi-watch              print accessibility-bus focus events with the classifier's verdict (Linux)
  zmk-vim-mode hid-scan [--all]         list the HID keyboards this host sees and the LEDs they expose (macOS)
  zmk-vim-mode doctor                   check permissions, devices, editors, status bar, tmux, udev
  zmk-vim-mode version

Environment: ZMK_VIM_MODE_SOCKET overrides the socket path (default ~/.local/state/zmk-vim-mode/daemon.sock).
`

// ZMK's default USB/BLE identifiers, shared by every stock ZMK board and by
// the udev rule this project ships.
const (
	zmkVendorID  = 0x1d50
	zmkProductID = 0x615e
)

type deviceFilter struct {
	vid, pid    uint16
	also        leds.ID // a second device, driven along with vid:pid
	name        string
	anyKeyboard bool
}

// newDeviceFilter turns the device flags into a filter. LED capability alone
// is not a usable discriminator -- ordinary keyboards declare the same five
// indicators, so a capability-only filter writes to unrelated devices -- so the
// default names its devices: ZMK boards, and the Universal Dongle, behind which
// a ZMK keyboard is seen under the dongle's own id. --vid or --pid drives
// exactly what was asked, --any-vendor everything.
func newDeviceFilter(vid, pid, name string, anyKeyboard, anyVendor bool) (deviceFilter, error) {
	f := deviceFilter{name: name, anyKeyboard: anyKeyboard, vid: zmkVendorID, pid: zmkProductID}
	if anyVendor {
		f.vid, f.pid = 0, 0
	} else if vid == "" && pid == "" {
		f.also = leds.UniversalDongle
	}
	var err error
	if vid != "" {
		if f.vid, err = parseHex16(vid); err != nil {
			return f, fmt.Errorf("--vid: %w", err)
		}
	}
	if pid != "" {
		if f.pid, err = parseHex16(pid); err != nil {
			return f, fmt.Errorf("--pid: %w", err)
		}
	}
	return f, nil
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "daemon":
		err = runDaemon(args)
	case "set":
		err = runSet(args)
	case "status":
		err = runStatus(args)
	case "devices":
		err = runDevices(args)
	case "start", "stop", "restart":
		err = runService(cmd, args)
	case "install":
		err = runInstall(args)
	case "uninstall":
		err = install.Uninstall(os.Stdout)
	case "doctor":
		err = doctor.Run(os.Stdout, server.DefaultSocketPath(), Version)
	case "atspi-watch":
		err = runATSPIWatch(args)
	case "hid-scan":
		err = runHIDScan(args)
	case "version", "--version", "-v":
		fmt.Printf("zmk-vim-mode %s (%s)\n", Version, platformName)
	case "help", "-h", "--help":
		fmt.Print(usageText)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usageText)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newLogger(level string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("bad --log-level %q", level)
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})), nil
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	sock := fs.String("socket", server.DefaultSocketPath(), "unix socket path")
	level := fs.String("log-level", "info", "debug|info|warn|error")
	var legacy, terminals, guis stringList
	fs.Var(&legacy, "legacy-app", "extra legacy app class, optionally kind:class (repeatable)")
	fs.Var(&terminals, "terminal-app", "extra terminal app class (repeatable)")
	fs.Var(&guis, "gui-nvim-app", "extra Neovim GUI app class (repeatable)")
	noTitle := fs.Bool("no-title-heuristic", false, "disable 'window title starts with nvim/vim or ends with \" - NVIM\" → legacy' fallback")
	vid := fs.String("vid", "", "vendor id to drive, hex (default ZMK's 1d50, and the Universal Dongle)")
	pid := fs.String("pid", "", "product id to drive, hex (default ZMK's 615e, and the Universal Dongle)")
	name := fs.String("device-name", "", "only drive keyboards whose name contains this")
	anyKb := fs.Bool("any-keyboard", false, "do not require Compose+Kana+Scroll LED capability")
	anyVendor := fs.Bool("any-vendor", false,
		"drive any vendor's keyboards, not just ZMK's 1d50:615e and the Universal Dongle — most keyboards declare the same "+
			"five LED indicators, so this will write to unrelated keyboards too")
	offDelay := fs.Duration("startup-off-delay", 1500*time.Millisecond, "delay before the first OFF write after start")
	atspiOn := fs.Bool("atspi", false,
		"follow keyboard focus inside VSCode through the accessibility bus (AT-SPI2); "+
			"turns accessibility on for every application of the session, as a screen reader would")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log, err := newLogger(*level)
	if err != nil {
		return err
	}
	rules := state.DefaultRules()
	for _, l := range legacy {
		kind, class := "", l
		if i := strings.IndexByte(l, ':'); i > 0 {
			kind, class = l[:i], l[i+1:]
		}
		rules.LegacyApps = append(rules.LegacyApps, state.AppRule{Kind: kind, Classes: []string{class}})
	}
	rules.TerminalApps = append(rules.TerminalApps, terminals...)
	rules.GUINvimApps = append(rules.GUINvimApps, guis...)
	if *noTitle {
		rules.TitleLegacy = nil
	}
	f, err := newDeviceFilter(*vid, *pid, *name, *anyKb, *anyVendor)
	if err != nil {
		return err
	}

	d, err := daemon.New(daemon.Options{
		SocketPath: *sock, Rules: rules, Log: log, Version: Version, StartupOffDelay: *offDelay,
		Backend: newBackend(log, f), Focus: newFocusWatcher(log), Widget: newWidgetWatcher(log, *atspiOn),
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err = d.Run(ctx)
	if errors.Is(err, server.ErrAlreadyRunning) {
		return err
	}
	return err
}

func parseHex16(s string) (uint16, error) {
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 16)
	return uint16(v), err
}

func runSet(args []string) error {
	fs := flag.NewFlagSet("set", flag.ContinueOnError)
	ttl := fs.Duration("ttl", 0, "expire the override after this duration")
	sticky := fs.Bool("sticky", false, "keep the override when the frontmost app changes")
	noToggle := fs.Bool("no-toggle", false, "keep an override already in this mode instead of returning to auto")
	sock := fs.String("socket", server.DefaultSocketPath(), "unix socket path")
	// allow "set insert --ttl 5s" as well as "set --ttl 5s insert"
	var mode string
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		mode, rest = rest[0], rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if mode == "" && fs.NArg() > 0 {
		mode = fs.Arg(0)
	}
	if mode == "" {
		return errors.New("usage: zmk-vim-mode set <off|normal|insert|visual|cmdline|raw|legacy|manual|auto> [--ttl 30s] [--sticky] [--no-toggle]")
	}
	reply, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TSet, Mode: mode,
		TTLMs: int(ttl.Milliseconds()), Sticky: *sticky, NoToggle: *noToggle}, 2*time.Second)
	if err != nil {
		return err
	}
	if reply.T == proto.TError {
		return fmt.Errorf("%s: %s", reply.Err, reply.Message)
	}
	fmt.Printf("code=%d mode=%s (%s)\n", deref(reply.Code), reply.Mode, reply.Reason)
	return nil
}

// barTimeout bounds a `status --bar` request. Bars poll once a second, and a
// request keeps redialling a missing socket until its deadline, so with the
// daemon down every poll would otherwise take the full two seconds.
const barTimeout = 700 * time.Millisecond

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print raw JSON")
	asBar := fs.Bool("bar", false, "print one JSON line for a status bar: text (empty while vim mode is off), tooltip, class")
	sock := fs.String("socket", server.DefaultSocketPath(), "unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *asBar {
		// Failures are printed, not returned: a bar reads stdout only, and would
		// show nothing where it should show that the daemon is down.
		reply, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TStatus}, barTimeout)
		return json.NewEncoder(os.Stdout).Encode(indicator.FromReply(reply, err))
	}
	reply, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TStatus}, 2*time.Second)
	if err != nil {
		return err
	}
	if reply.Status == nil {
		return errors.New("malformed status reply")
	}
	st := reply.Status
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	if st.Version != "" && st.Version != Version {
		fmt.Printf("daemon   : %s (this CLI is %s — run: zmk-vim-mode restart)\n", st.Version, Version)
	}
	fmt.Printf("decision : %s (code %d) — %s\n", st.Mode, st.Code, st.Reason)
	if st.Frontmost != nil {
		if st.Frontmost.Known {
			fmt.Printf("frontmost: %s", st.Frontmost.Class)
			if st.Frontmost.PID != 0 {
				fmt.Printf(" (pid %d)", st.Frontmost.PID)
			}
			fmt.Println()
		} else {
			fmt.Println("frontmost: unknown (no focus backend) — trusting clients")
		}
	}
	if st.Widget != nil {
		where := "text editor"
		if !st.Widget.Editor {
			where = "elsewhere"
		}
		fmt.Printf("focus    : %s (%s, via the accessibility bus)\n", where, st.Widget.Detail)
	}
	if st.Override != nil {
		fmt.Printf("override : %s", overrideLabel(st.Override))
		if st.Override.LeftMs > 0 {
			fmt.Printf(" (%s left)", (time.Duration(st.Override.LeftMs) * time.Millisecond).Round(time.Second))
		}
		if st.Override.Sticky {
			fmt.Print(" sticky")
		}
		fmt.Println()
	}
	fmt.Printf("clients  : %d\n", len(st.Clients))
	for _, c := range st.Clients {
		foc := "focus=?"
		if c.Focused != nil {
			foc = fmt.Sprintf("focus=%v", *c.Focused)
		}
		extra := ""
		if c.App != "" {
			extra += " app=" + c.App
		}
		if c.Nested {
			extra += " nested"
		}
		if c.TTLLeftMs != 0 {
			extra += fmt.Sprintf(" ttl=%dms", c.TTLLeftMs)
		}
		fmt.Printf("  #%d %s pid=%d mode=%s %s idle=%dms%s\n", c.ID, c.Kind, c.PID, c.Mode, foc, c.IdleMs, extra)
	}
	fmt.Printf("devices  : %d\n", len(st.Devices))
	printDevices(st.Devices)
	fmt.Printf("uptime   : %s\n", (time.Duration(st.UptimeS) * time.Second))
	return nil
}

func overrideLabel(o *proto.OverrideInfo) string {
	if o.Manual {
		return "manual (editor tracking with legacy fallback)"
	}
	return o.Mode
}

func runDevices(args []string) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	sock := fs.String("socket", server.DefaultSocketPath(), "unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	reply, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TDevices}, 2*time.Second)
	if err != nil {
		return err
	}
	if len(reply.Devices) == 0 {
		fmt.Println("no keyboards with Compose+Kana+Scroll LEDs found.")
		fmt.Println(noDevicesHint)
		return nil
	}
	printDevices(reply.Devices)
	return nil
}

// serviceTimeout bounds the wait for a daemon that was just started: the
// service manager returns as soon as the process exists, before it listens.
// keyboardWait bounds the wait for its first keyboard after that.
const (
	serviceTimeout = 5 * time.Second
	keyboardWait   = 3 * time.Second
)

// runService starts, stops or restarts the installed user service. After a
// start or restart it waits for the daemon to answer and lists the keyboards:
// a restart is usually what makes a new permission take effect, and the
// writable column is what says whether it did.
func runService(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	sock := fs.String("socket", server.DefaultSocketPath(), "unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var err error
	switch cmd {
	case "start":
		err = install.Start(os.Stdout)
	case "stop":
		return install.Stop(os.Stdout)
	case "restart":
		err = install.Restart(os.Stdout)
	}
	if err != nil {
		return err
	}
	reply, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TStatus}, serviceTimeout)
	if err != nil {
		return fmt.Errorf("the daemon is not answering: %w; `zmk-vim-mode doctor` says why", err)
	}
	if reply.Status == nil {
		return errors.New("malformed status reply")
	}
	st := reply.Status
	// A daemon that has just started answers before it has found the
	// keyboards (on macOS they arrive a moment later), so give them a little
	// time before reporting none.
	for deadline := time.Now().Add(keyboardWait); len(st.Devices) == 0 && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		if r, err := server.Request(*sock, proto.Msg{V: proto.Version, T: proto.TStatus}, time.Second); err == nil && r.Status != nil {
			st = r.Status
		}
	}
	fmt.Printf("daemon   : up %s, %s\n", time.Duration(st.UptimeS)*time.Second, st.Version)
	if len(st.Devices) == 0 {
		fmt.Println("keyboards: none found; `zmk-vim-mode doctor` says why")
		return nil
	}
	fmt.Println("keyboards:")
	printDevices(st.Devices)
	return nil
}

func printDevices(devs []proto.Device) {
	for _, d := range devs {
		last := "-"
		if d.LastCode != nil {
			last = fmt.Sprintf("%d (%s)", *d.LastCode, state.ModeName(*d.LastCode))
		}
		w := "writable"
		if !d.Writable {
			w = "NOT writable"
		}
		fmt.Printf("  %s  %s  %s  %04x:%04x  last=%s  %s", d.ID, d.Product, d.Transport, d.VID, d.PID, last, w)
		if d.Note != "" {
			fmt.Printf("  [%s]", d.Note)
		}
		fmt.Println()
	}
}

func runInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	nvim := fs.Bool("nvim", false, "print the lazy.nvim plugin spec")
	tmux := fs.Bool("tmux", false, "print the tmux focus-events line")
	udev := fs.Bool("udev", false, "print the udev rule (Linux)")
	noService := fs.Bool("no-service", false, "do not install/enable the user service")
	vscode := fs.Bool("vscode", false, "apply the VSCode settings the daemon relies on and install the companion extension + vscode-neovim via the `code` CLI")
	atspiOn := fs.Bool("atspi", false, "start the daemon with --atspi (follow focus inside VSCode through the accessibility bus)")
	obsidian := fs.Bool("obsidian", false, "copy the Obsidian plugin into every registered vault and enable it")
	intellij := fs.Bool("intellij", false, "build the IntelliJ plugin against each installed JetBrains IDE and install it (needs IdeaVim)")
	noPath := fs.Bool("no-path", false, "do not add the binary's directory to PATH in your shell profile")
	noOpen := fs.Bool("no-open", false, "do not open the macOS Privacy & Security panes that need a manual grant")
	hammerspoon := fs.Bool("hammerspoon", false, "install the menu bar indicator as a Hammerspoon Spoon and start it from init.lua (macOS)")
	omarchy := fs.Bool("omarchy", false, "install the bar widget plugin into Omarchy's Quattro shell and put it in the bar (Linux)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return install.Run(os.Stdout, install.Options{Nvim: *nvim, Tmux: *tmux, Udev: *udev, VSCode: *vscode, Obsidian: *obsidian, IntelliJ: *intellij, Hammerspoon: *hammerspoon, Omarchy: *omarchy, ATSPI: *atspiOn, Service: !*noService, PathEntry: !*noPath, OpenPrivacy: !*noOpen, Version: Version})
}

func deref(p *uint8) uint8 {
	if p == nil {
		return 0
	}
	return *p
}

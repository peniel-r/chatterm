package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/StarGames2025/Logger"

	"github.com/peniel-r/chatterm/internal/client"
	"github.com/peniel-r/chatterm/internal/db"
	"github.com/peniel-r/chatterm/internal/ipc"
	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	"github.com/peniel-r/chatterm/internal/teams"
)

// Process exit codes.
const (
	exitError            = 1
	exitDBInitError      = 10
	exitDeviceStoreError = 11
	// exitLoggedOut: the session ended. A service manager or the next
	// chatterm starts the backend again, which then pairs anew.
	exitLoggedOut = 12
)

// version is set at build time: -ldflags "-X main.version=1.0.0".
var version = "dev"

// maxLogSize is when .log is moved to .log.1 at startup, so it never grows past twice this.
const maxLogSize = 5 << 20

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "write debug details, including message text, to the log")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `Chatterm backend for chatterm: stays connected, keeps receiving
messages and shows desktop notifications, also while no TUI is open.
chatterm starts it if it is not running; it can also run as a service.

Usage: chatterm-backend [--debug] [--version] [--help]

Frontends connect to ./backend.sock and speak JSON lines (see internal/ipc).
Session, chat history, media and the log (.log) are kept in the current folder.

Options:
`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("chatterm-backend " + version)
		return
	}
	os.Exit(run(*debug))
}

// fail logs an error and also prints it, since the log file is easy to miss.
func fail(logger *Logger.Logger, code int, msg string) int {
	logger.Error(msg)
	fmt.Fprintln(os.Stderr, "Error: "+msg)
	return code
}

func run(debug bool) int {
	makePrivate()
	if fi, err := os.Stat(".log"); err == nil && fi.Size() > maxLogSize {
		os.Rename(".log", ".log.1")
	}
	// Only one backend per data folder: a second one would fight over the session.
	if c, err := ipc.Dial(); err == nil {
		c.Close()
		fmt.Fprintln(os.Stderr, "Error: chatterm-backend is already running in this folder")
		return exitError
	}
	// whatsmeow logs to stdout: into the log file, as there may be no terminal.
	if f, err := os.OpenFile(".log", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		os.Stdout = f
		defer f.Close()
	}
	level := Logger.INFO
	if debug {
		level = Logger.DEBUG
	}
	logger, err := Logger.NewLogger(level, "./.log", false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Failed to create logger: "+err.Error())
		return exitError
	}
	logger.Info("Starting Chatterm backend " + version + "...")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Message database is optional: without it messages are kept in memory only.
	msgStore, err := db.NewStore(logger)
	if err != nil {
		logger.Warning("Message DB init failed, messages will not be persisted: " + err.Error())
	}
	defer func() {
		msgStore.Close()
		logger.Info("Message database closed")
	}()

	appState := state.New(msgStore, logger)
	// Load persisted messages before connecting, so that live and history
	// events are merged into them instead of racing with the load.
	appState.LoadPersisted(msgStore.LoadAllMessages())

	enabled, err := enabledProviders(os.Getenv("CHATTERM_PROVIDERS"), teamsConfigured())
	if err != nil {
		return fail(logger, exitError, err.Error())
	}
	providers := provider.NewRegistry()
	if enabled["wa"] {
		whatsapp, err := client.Open(ctx, appState)
		switch {
		case errors.Is(err, client.ErrStoreInit):
			return fail(logger, exitDBInitError, err.Error())
		case err != nil:
			return fail(logger, exitDeviceStoreError, err.Error())
		}
		providers.Register(whatsapp)
	}
	if enabled["teams"] {
		cfg, _ := teams.ConfigFromEnv()
		providers.Register(teams.New(appState, cfg))
	}
	logger.Info("Chat services: " + strings.Join(enabledNames(enabled), ", "))

	srv := ipc.NewServer(appState, providers)
	go srv.Run()
	ln, err := ipc.Listen()
	if err != nil {
		return fail(logger, exitError, "Listen on "+ipc.Endpoint+": "+err.Error())
	}
	defer func() {
		ln.Close() // also removes the socket file on unix
		ipc.Cleanup()
	}()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				srv.Serve(conn, conn)
			}()
		}
	}()
	logger.Info("Listening on " + ipc.Endpoint)

	// Every provider comes up on its own; the backend runs until a frontend
	// asks it to stop, a signal arrives, or no provider is left.
	stop := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-srv.Shutdown():
			logger.Info("Stop requested by a frontend")
		case <-sigCh:
		}
		close(stop)
	}()
	outcome, err := providers.Run(ctx, srv, stop, logger, func(id string, err error) { appState.SetError(id, err.Error()) })
	switch outcome {
	case provider.Failed:
		return fail(logger, exitError, err.Error())
	case provider.LoggedOut:
		logger.Warning("Logged out: stopping, the next start pairs again")
		time.Sleep(time.Second) // lets connected frontends see "logged out"
		return exitLoggedOut
	}
	logger.Info("Chatterm backend shutdown complete")
	return 0
}

func teamsConfigured() bool {
	_, ok := teams.ConfigFromEnv()
	return ok
}

// enabledProviders is the set of chat services to run. list is
// $CHATTERM_PROVIDERS, comma separated ("wa", "teams"); empty means WhatsApp,
// plus Teams if it is configured.
func enabledProviders(list string, teamsOn bool) (map[string]bool, error) {
	on := map[string]bool{}
	if strings.TrimSpace(list) == "" {
		on["wa"], on["teams"] = true, teamsOn
		return on, nil
	}
	for _, name := range strings.Split(list, ",") {
		switch name = strings.ToLower(strings.TrimSpace(name)); name {
		case "wa", "whatsapp":
			on["wa"] = true
		case "teams":
			if !teamsOn {
				return nil, errors.New("CHATTERM_PROVIDERS names teams, but CHATTERM_TEAMS_CLIENT_ID is not set")
			}
			on["teams"] = true
		default:
			return nil, fmt.Errorf("CHATTERM_PROVIDERS: unknown service %q (use wa, teams)", name)
		}
	}
	return on, nil
}

func enabledNames(on map[string]bool) []string {
	var out []string
	for _, n := range []string{"wa", "teams"} {
		if on[n] {
			out = append(out, n)
		}
	}
	return out
}

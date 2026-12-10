// Command whatsapp-tui-bt is a Bubble Tea + Lip Gloss frontend for
// whatsapp-backend: a prototype that speaks the same JSON-lines protocol as
// the Rust ratatui frontend (internal/ipc), to compare the two.
package main

import (
	"flag"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"
)

// version is set at build time: -ldflags "-X main.version=1.0.0".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "start the backend with debug details, including message text, in the log")
	stopBackend := flag.Bool("stop", false, "stop the backend and exit")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `WhatsApp in your terminal (Bubble Tea prototype frontend).

Usage: whatsapp-tui-bt [--debug] [--stop] [--version] [--help]

Connects to whatsapp-backend in the current folder, starting it first if it
is not running: found next to this program, on PATH, or at $WHATSAPP_BACKEND.

Options:
`)
		flag.PrintDefaults()
	}
	flag.Parse()
	switch {
	case *showVersion:
		fmt.Println("whatsapp-tui-bt " + version)
		return
	case *stopBackend:
		if err := stop(); err != nil {
			fmt.Fprintln(os.Stderr, "Error: "+err.Error())
			os.Exit(1)
		}
		fmt.Println("whatsapp-backend stopped")
		return
	}

	conn, err := connect(*debug)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+err.Error())
		os.Exit(1)
	}
	l := &link{debug: *debug}
	m := newModel(l, conn)
	l.prog = tea.NewProgram(m)
	go pump(l.prog, conn)
	if _, err := l.prog.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+err.Error())
		os.Exit(1)
	}
	if m.err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+m.err.Error())
		os.Exit(1)
	}
}

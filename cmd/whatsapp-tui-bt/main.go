// Command whatsapp-tui-bt is a Bubble Tea + Lip Gloss frontend for
// whatsapp-backend: a prototype that speaks the same JSON-lines protocol as
// the Rust ratatui frontend (internal/ipc), to compare the two.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
)

// version is set at build time: -ldflags "-X main.version=1.0.0".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "start the backend with debug details, including message text, in the log")
	stopBackend := flag.Bool("stop", false, "stop the backend and exit")
	images := flag.String("images", "", "how to draw images: auto, kitty, sixel, iterm2 or halfblocks (default $WHATSAPP_TUI_IMAGES; kitty in termica, auto elsewhere)")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `WhatsApp in your terminal (Bubble Tea prototype frontend).

Usage: whatsapp-tui-bt [--debug] [--stop] [--images <protocol>] [--version] [--help]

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

	mode, err := imageProtocol(imageChoice(*images), os.Getenv("TERMICA") != "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+err.Error())
		os.Exit(2)
	}

	conn, err := connect(*debug)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+err.Error())
		os.Exit(1)
	}
	l := &link{debug: *debug}
	m := newModel(l, conn)
	if w, h, ok := cellSize(os.Getenv("WHATSAPP_TUI_CELL"), os.Getenv("TERMICA") != ""); ok {
		m.cellW, m.cellH = w, h
		m.support = tea.ImageSupportMsg{CellWidth: w, CellHeight: h}
	}
	if mode.direct {
		m.direct = &kittyLayer{settle: 250 * time.Millisecond}
	}
	l.prog = tea.NewProgram(m, tea.WithImageProtocol(mode.proto))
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

package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// imageMode is how images are drawn.
type imageMode struct {
	proto  tea.ImageProtocol // what Bubble Tea draws with
	direct bool              // we draw them ourselves, with plain Kitty placements (kittylayer.go)
}

// imageProtocol picks the mode. choice is --images, else
// $WHATSAPP_TUI_IMAGES: auto, kitty, direct, sixel, iterm2 or halfblocks.
//
// Auto trusts the terminal's answer, except in termica (it sets TERMICA=1):
// there ConPTY hides the Kitty answer and reports Sixel, which termica can't
// draw, so detection picks Sixel and images stay blank. Termica draws Kitty
// graphics but not the Unicode placeholders Bubble Tea's own Kitty mode uses,
// so it gets "direct": plain Kitty placements.
func imageProtocol(choice string, inTermica bool) (imageMode, error) {
	switch strings.ToLower(strings.TrimSpace(choice)) {
	case "":
		if inTermica {
			return imageMode{tea.ImageProtocolKitty, true}, nil
		}
		return imageMode{}, nil
	case "auto":
		return imageMode{}, nil
	case "kitty":
		return imageMode{tea.ImageProtocolKitty, false}, nil
	case "direct":
		return imageMode{tea.ImageProtocolKitty, true}, nil
	case "sixel":
		return imageMode{tea.ImageProtocolSixel, false}, nil
	case "iterm2":
		return imageMode{tea.ImageProtocolITerm2, false}, nil
	case "halfblocks":
		return imageMode{tea.ImageProtocolHalfBlocks, false}, nil
	}
	return imageMode{}, fmt.Errorf("unknown image protocol %q: want auto, kitty, direct, sixel, iterm2 or halfblocks", choice)
}

// imageChoice is the flag value, else the environment's.
func imageChoice(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	return os.Getenv("WHATSAPP_TUI_IMAGES")
}

// termicaCell is the cell size in pixels of termica's built-in font at its
// default size, which is what it prints at startup.
const termicaCellW, termicaCellH = 10, 24

// cellSize is the size of a terminal cell in pixels, which gives an image's
// box its shape: $WHATSAPP_TUI_CELL ("10x24"), else termica's. ok is false
// when neither applies and the terminal's own answer is used.
//
// Termica can't tell the program: ConPTY swallows the reply to the size query,
// so Bubble Tea would assume 10x20 and stretch pictures by a fifth.
func cellSize(env string, inTermica bool) (w, h int, ok bool) {
	if env != "" {
		if _, err := fmt.Sscanf(strings.ToLower(strings.TrimSpace(env)), "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
			return w, h, true
		}
		return 0, 0, false
	}
	if inTermica {
		return termicaCellW, termicaCellH, true
	}
	return 0, 0, false
}

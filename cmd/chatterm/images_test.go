package main

import (
	"image"
	"image/color"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/peniel-r/chatterm/internal/ipc"
)

func TestImageProtocol(t *testing.T) {
	auto := imageMode{}
	direct := imageMode{tea.ImageProtocolKitty, true}
	for _, c := range []struct {
		choice    string
		inTermica bool
		want      imageMode
	}{
		{"sixel", true, imageMode{tea.ImageProtocolSixel, false}}, // explicit choices win, also in termica
		{" Kitty ", true, imageMode{tea.ImageProtocolKitty, false}},
		{"iterm2", false, imageMode{tea.ImageProtocolITerm2, false}},
		{"halfblocks", true, imageMode{tea.ImageProtocolHalfBlocks, false}},
		{"direct", false, direct},
		{"auto", true, auto}, // trust the terminal even in termica
		{"", true, direct},   // termica can't draw placeholders or Sixel
		{"", false, auto},
	} {
		got, err := imageProtocol(c.choice, c.inTermica)
		if err != nil || got != c.want {
			t.Errorf("imageProtocol(%q, %v) = %v, %v; want %v", c.choice, c.inTermica, got, err, c.want)
		}
	}
	if _, err := imageProtocol("nonsense", true); err == nil {
		t.Error("an unknown protocol was accepted")
	}
}

func TestImageChoicePrefersFlag(t *testing.T) {
	t.Setenv("CHATTERM_IMAGES", "sixel")
	if got := imageChoice(""); got != "sixel" {
		t.Errorf("environment: %q", got)
	}
	if got := imageChoice("kitty"); got != "kitty" {
		t.Errorf("flag: %q", got)
	}
}

// ── kitty layer ───────────────────────────────────────────────────────────

func solid(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 99, 255})
		}
	}
	return img
}

var (
	placeRe = regexp.MustCompile(`\x1b\[(\d+);(\d+)H\x1b_Ga=p,i=(\d+),p=(\d+),x=(\d+),y=(\d+),w=(\d+),h=(\d+),c=(\d+),r=(\d+),C=1,z=1,q=2\x1b\\`)
	sendRe  = regexp.MustCompile(`\x1b_Ga=t,i=(\d+),f=100,q=2,m=[01];`)
)

func clipTo(r image.Rectangle) *image.Rectangle { return &r }

func TestKittyLayerPlacesOnceAndCrops(t *testing.T) {
	l := &kittyLayer{}
	pic := solid(200, 100)
	full := image.Rect(0, 0, 100, 40)
	img := tea.Image{Image: pic, Key: "a", X: 10, Y: 5, Width: 20, Height: 10, Clip: &full}

	seq := l.sync([]tea.Image{img})
	if got := len(sendRe.FindAllString(seq, -1)); got != 1 {
		t.Fatalf("transmissions = %d, want 1", got)
	}
	if !strings.Contains(seq, "\x1b_Ga=d,d=a,q=2\x1b\\") || !strings.HasPrefix(seq[strings.Index(seq, "\x1b7"):], "\x1b7") ||
		!strings.HasSuffix(seq, "\x1b8") {
		t.Fatalf("placements must follow a delete and sit between cursor save and restore: %q", seq)
	}
	m := placeRe.FindStringSubmatch(seq)
	if m == nil {
		t.Fatalf("no placement in %q", seq)
	}
	// Cursor is 1-based: row 5 → 6, col 10 → 11; the whole picture in 20x10 cells.
	if want := []string{"6", "11", "1", "1", "0", "0", "200", "100", "20", "10"}; strings.Join(m[1:], ",") != strings.Join(want, ",") {
		t.Fatalf("placement %v, want %v", m[1:], want)
	}

	if again := l.sync([]tea.Image{img}); again != "" {
		t.Fatalf("an unchanged screen produced %q", again)
	}

	// Moved: placed again, but the picture is not sent again.
	img.X = 12
	seq = l.sync([]tea.Image{img})
	if sendRe.MatchString(seq) || !placeRe.MatchString(seq) {
		t.Fatalf("a moved image must be re-placed without retransmitting: %q", seq)
	}

	// Scrolled under the top edge of the pane: only the lower part is shown,
	// from the matching part of the picture.
	img.Y = 5 - 4
	clip := image.Rect(0, 5, 100, 40)
	img.Clip = &clip
	m = placeRe.FindStringSubmatch(l.sync([]tea.Image{img}))
	// 4 of 10 rows are above the clip: starts 40% down (y=40), 6 rows of 10 → 60 px.
	if want := []string{"6", "13", "1", "1", "0", "40", "200", "60", "20", "6"}; m == nil || strings.Join(m[1:], ",") != strings.Join(want, ",") {
		t.Fatalf("cropped placement %v, want %v", m, want)
	}

	// Scrolled out entirely: the placement is deleted, nothing is placed.
	clip = image.Rect(0, 30, 100, 40)
	seq = l.sync([]tea.Image{img})
	if placeRe.MatchString(seq) || !strings.Contains(seq, "a=d,d=a") {
		t.Fatalf("a hidden image must only be deleted: %q", seq)
	}
	if again := l.sync([]tea.Image{img}); again != "" {
		t.Fatalf("still hidden, but produced %q", again)
	}
}

func TestKittyLayerClearForgetsPictures(t *testing.T) {
	l := &kittyLayer{}
	clip := image.Rect(0, 0, 80, 40)
	img := tea.Image{Image: solid(50, 50), Key: "a", X: 1, Y: 1, Width: 10, Height: 5, Clip: &clip}
	l.sync([]tea.Image{img})
	if got := l.clear(); !strings.Contains(got, "a=d,d=A") {
		t.Fatalf("clear = %q", got)
	}
	// The terminal dropped the picture, so it has to be sent again.
	if seq := l.sync([]tea.Image{img}); !sendRe.MatchString(seq) {
		t.Fatalf("no retransmission after clear: %q", seq)
	}
}

func TestKittyLayerScalesDownAndChunksLargePictures(t *testing.T) {
	l := &kittyLayer{}
	// Noise does not compress, so the PNG needs several chunks.
	big := image.NewNRGBA(image.Rect(0, 0, 3000, 1500))
	for i := range big.Pix {
		big.Pix[i] = uint8(i * 2654435761 >> 13)
	}
	clip := image.Rect(0, 0, 80, 40)
	seq := l.sync([]tea.Image{{Image: big, Key: "big", X: 0, Y: 0, Width: 40, Height: 20, Clip: &clip}})
	if got := l.sent["big"]; got.w != maxSentPixels || got.h != maxSentPixels/2 {
		t.Fatalf("sent as %dx%d, want %dx%d", got.w, got.h, maxSentPixels, maxSentPixels/2)
	}
	chunks := regexp.MustCompile(`\x1b_G(?:a=t[^;]*,)?m=([01]);([^\x1b]*)\x1b\\`).FindAllStringSubmatch(seq, -1)
	if len(chunks) < 2 {
		t.Fatalf("%d chunks, want several", len(chunks))
	}
	for i, c := range chunks {
		if len(c[2]) > apcChunk {
			t.Fatalf("chunk %d is %d bytes, over %d", i, len(c[2]), apcChunk)
		}
		if last := i == len(chunks)-1; (c[1] == "0") != last {
			t.Fatalf("chunk %d has m=%s", i, c[1])
		}
	}
}

func TestKittyLayerCapsStoredPictures(t *testing.T) {
	l := &kittyLayer{}
	clip := image.Rect(0, 0, 80, 40)
	var seq string
	for i := range maxSentImages + 1 {
		seq = l.sync([]tea.Image{{Image: solid(8, 8), Key: string(rune('A' + i)), X: 0, Y: 0, Width: 4, Height: 2, Clip: &clip}})
	}
	if !strings.Contains(seq, "a=d,d=A") || len(l.sent) != 1 {
		t.Fatalf("stored %d pictures, over the cap, and no free: %q", len(l.sent), seq[:min(len(seq), 80)])
	}
}

// With the layer on, Bubble Tea must not draw the images too, and the model
// asks for them through the layer after every update.
func TestDirectModeKeepsImagesOutOfTheView(t *testing.T) {
	path := writePNG(t, 400, 200)
	m, _ := newTestModel(100, 30)
	m.direct = &kittyLayer{}
	pic := msg("p", false, "")
	pic.ImagePath = path
	openChat(m, []ipc.Message{pic})
	if got := len(m.View().Images); got != 0 {
		t.Fatalf("View().Images = %d in direct mode", got)
	}
	if got := len(m.screenImages()); got != 1 {
		t.Fatalf("screenImages = %d, want 1", got)
	}
	if len(m.direct.shown) != 1 {
		t.Fatalf("the messages update did not place the image: shown %d", len(m.direct.shown))
	}
	if _, cmd := m.Update(tickMsg{}); cmd == nil || len(m.direct.shown) != 1 {
		t.Fatalf("a redraw must keep the image: shown %d", len(m.direct.shown))
	}
	// Another chat has no picture: it is taken off the screen.
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if len(m.direct.shown) != 0 {
		t.Fatalf("image still shown after switching chats: %d", len(m.direct.shown))
	}
	send(m, ipc.Event{Type: "messages", Chat: "2", Messages: []ipc.Message{pic}})
	if len(m.direct.shown) != 1 {
		t.Fatalf("shown %d, want the new chat's image", len(m.direct.shown))
	}
	// Quitting takes them off the screen and stops placing new ones.
	m.focus = focusChats
	m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if m.direct.shown != nil || !m.quitting {
		t.Fatalf("after quit: shown %v, quitting %v", m.direct.shown, m.quitting)
	}
}

// A resize repaints the screen, and the terminal deletes the pictures with it:
// nothing is placed until the repaint is over, and everything is sent again.
func TestKittyLayerWaitsForTheRepaintAfterAResize(t *testing.T) {
	l := &kittyLayer{settle: time.Hour}
	clip := image.Rect(0, 0, 80, 40)
	img := tea.Image{Image: solid(50, 50), Key: "a", X: 1, Y: 1, Width: 10, Height: 5, Clip: &clip}
	if seq := l.sync([]tea.Image{img}); !sendRe.MatchString(seq) || !placeRe.MatchString(seq) {
		t.Fatalf("first placement: %q", seq)
	}

	if wait := l.resized(); wait != time.Hour {
		t.Fatalf("resized() = %v, want the settle time", wait)
	}
	if seq := l.sync([]tea.Image{img}); seq != "" {
		t.Fatalf("placed during the repaint: %q", seq)
	}
	l.holdUntil = time.Time{} // the repaint is over
	seq := l.sync([]tea.Image{img})
	if !sendRe.MatchString(seq) || !placeRe.MatchString(seq) {
		t.Fatalf("after the repaint the picture must be sent and placed again: %q", seq)
	}
}

func TestDirectModeResizeHoldsPlacementsAndSchedulesThem(t *testing.T) {
	path := writePNG(t, 400, 200)
	m, _ := newTestModel(100, 30)
	m.direct = &kittyLayer{settle: time.Hour}
	pic := msg("p", false, "")
	pic.ImagePath = path
	openChat(m, []ipc.Message{pic})
	if len(m.direct.shown) != 1 {
		t.Fatalf("shown %d before the resize", len(m.direct.shown))
	}
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	if len(m.direct.shown) != 0 || cmd == nil {
		t.Fatalf("after a resize: shown %d, cmd %v: the layer must forget its images and ask to be woken", len(m.direct.shown), cmd)
	}
	// Still holding: other updates don't place anything.
	m.Update(tickMsg{})
	if len(m.direct.shown) != 0 {
		t.Fatal("placed while the repaint was still going on")
	}
	m.direct.holdUntil = time.Time{}
	m.Update(settledMsg{})
	if len(m.direct.shown) != 1 {
		t.Fatalf("shown %d after settling, want 1", len(m.direct.shown))
	}
}

func TestCellSize(t *testing.T) {
	for _, c := range []struct {
		env       string
		inTermica bool
		w, h      int
		ok        bool
	}{
		{"", true, 10, 24, true},    // termica can't report it
		{"", false, 0, 0, false},    // elsewhere the terminal answers
		{"8x16", true, 8, 16, true}, // an explicit size wins
		{" 12X30 ", false, 12, 30, true},
		{"nonsense", true, 0, 0, false}, // a bad value is not silently replaced by a guess
		{"0x20", false, 0, 0, false},
	} {
		w, h, ok := cellSize(c.env, c.inTermica)
		if w != c.w || h != c.h || ok != c.ok {
			t.Errorf("cellSize(%q, %v) = %d, %d, %v; want %d, %d, %v", c.env, c.inTermica, w, h, ok, c.w, c.h, c.ok)
		}
	}
}

func TestConfiguredCellSizeSurvivesTheTerminalsAnswer(t *testing.T) {
	m, _ := newTestModel(100, 30)
	m.cellW, m.cellH = 10, 24
	m.Update(tea.ImageSupportMsg{Protocol: tea.ImageProtocolSixel, CellWidth: 10, CellHeight: 20})
	if m.support.CellWidth != 10 || m.support.CellHeight != 24 || m.support.Protocol != tea.ImageProtocolSixel {
		t.Fatalf("support = %+v, want the configured cell size and the reported protocol", m.support)
	}
}

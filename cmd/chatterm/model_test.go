package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/peniel-r/chatterm/internal/ipc"
	"github.com/peniel-r/chatterm/internal/provider"
)

// sink is a backend connection that records what the model writes.
type sink struct {
	net.Conn
	buf bytes.Buffer
}

func (s *sink) Write(p []byte) (int, error) { return s.buf.Write(p) }
func (s *sink) Close() error                { return nil }

// requests are the commands written to the backend so far.
func (s *sink) requests(t *testing.T) []ipc.Request {
	t.Helper()
	var out []ipc.Request
	for _, l := range strings.Split(strings.TrimSpace(s.buf.String()), "\n") {
		if l == "" {
			continue
		}
		var r ipc.Request
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func newTestModel(w, h int) (*model, *sink) {
	s := &sink{}
	m := newModel(&link{}, s)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m, s
}

func send(m *model, e ipc.Event) { m.Update(backendMsg(e)) }

func press(m *model, k tea.KeyPressMsg) { m.Update(k) }

func typeText(m *model, s string) {
	for _, r := range s {
		press(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func chat(jid, name string, unread int) ipc.Chat {
	return ipc.Chat{ID: jid, Name: name, Search: strings.ToLower(name), Unread: unread, Time: "09:00"}
}

func msg(id string, fromMe bool, text string) ipc.Message {
	return ipc.Message{ID: id, FromMe: fromMe, Sender: "Alice", Content: text, Time: "09:00", Date: "May 6, 2026"}
}

func writePNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	path := filepath.Join(t.TempDir(), "pic.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

// openChat selects the first chat with msgs in it.
func openChat(m *model, msgs []ipc.Message) {
	send(m, ipc.Event{Type: "chats", Providers: online, Chats: []ipc.Chat{chat("1", "Alice", 3), chat("2", "Bob 🎉", 0)}})
	send(m, ipc.Event{Type: "messages", Chat: "1", Messages: msgs})
}

// Every size must produce exactly w columns by h lines: a ragged frame
// means a layout bug (border drift, wide characters, wrapping).
func TestViewFillsScreen(t *testing.T) {
	long := strings.Repeat("wörds and 日本語 and 😀 emoji ", 12) + strings.Repeat("x", 90)
	for _, size := range [][2]int{{80, 24}, {120, 40}, {42, 10}, {200, 60}} {
		m, _ := newTestModel(size[0], size[1])
		openChat(m, []ipc.Message{msg("a", false, long), msg("b", true, long), msg("c", true, "hi\nthere"),
			{ID: "d", Deleted: true, Placeholder: true, Date: "May 7, 2026", Time: "10:00"}})
		m.chats[0].Pinned = true
		for _, f := range []focus{focusChats, focusSearch, focusMessages, focusInput} {
			m.focus = f
			m.input = []rune("typed 日本語 text")
			m.cursor = len(m.input)
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) != size[1] {
				t.Fatalf("%v focus %d: %d lines, want %d", size, f, len(lines), size[1])
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w != size[0] {
					t.Fatalf("%v focus %d line %d is %d columns, want %d: %q", size, f, i, w, size[0], ansi.Strip(l))
				}
			}
		}
	}
}

func TestTooSmall(t *testing.T) {
	m, _ := newTestModel(30, 8)
	if got := m.View().Content; !strings.Contains(got, "too small") {
		t.Fatalf("view = %q", got)
	}
}

func TestImagePlacementAndClipping(t *testing.T) {
	path := writePNG(t, 400, 200)
	m, _ := newTestModel(100, 24)
	pic := msg("p", true, "caption")
	pic.ImagePath = path
	var msgs []ipc.Message
	for i := range 30 {
		msgs = append(msgs, msg(fmt.Sprint(i), false, "filler"))
	}
	msgs = append(msgs[:10], append([]ipc.Message{pic}, msgs[10:]...)...)
	openChat(m, msgs)

	d := m.dims()
	_, _, places := m.messageLines(d.msgInner)
	if len(places) != 1 {
		t.Fatalf("placements = %d, want 1", len(places))
	}
	p := places[0]
	if p.cols < 1 || p.rows < 1 || p.cols > d.msgInner-6 {
		t.Fatalf("image box %dx%d does not fit a %d-column pane", p.cols, p.rows, d.msgInner)
	}
	if got := p.cols + p.col; got != d.msgInner-1 {
		t.Fatalf("own image ends at column %d, want it right-aligned at %d", got, d.msgInner-1)
	}

	paneBottom := msgTopY + d.rows
	// Scroll through the whole chat: whenever the image is shown it must stay
	// inside the pane; it is dropped once fully scrolled out.
	shown := 0
	for off := 0; off <= m.maxMsgScroll(); off++ {
		m.msgScroll = off
		imgs := m.View().Images
		if len(imgs) > 1 {
			t.Fatalf("offset %d: %d images", off, len(imgs))
		}
		for _, im := range imgs {
			shown++
			c := im.Clip
			if c == nil || c.Empty() || c.Min.Y < msgTopY || c.Max.Y > paneBottom || c.Min.X < msgX || c.Max.X > msgX+d.msgInner {
				t.Fatalf("offset %d: clip %v leaves the message pane", off, c)
			}
			if im.Y != msgTopY+p.line-off {
				t.Fatalf("offset %d: image at row %d, want %d", off, im.Y, msgTopY+p.line-off)
			}
		}
		if (off+d.rows <= p.line || off >= p.line+p.rows) && len(imgs) != 0 {
			t.Fatalf("offset %d: image shown while scrolled out", off)
		}
	}
	if shown == 0 {
		t.Fatal("image never shown")
	}
}

func TestUnreadableImageKeepsLayout(t *testing.T) {
	m, _ := newTestModel(100, 24)
	bad := msg("p", false, "caption")
	bad.ImagePath = filepath.Join(t.TempDir(), "missing.png")
	openChat(m, []ipc.Message{bad})
	if imgs := m.View().Images; len(imgs) != 0 {
		t.Fatalf("images = %d", len(imgs))
	}
}

func TestSelectionFollowsChatOnReorder(t *testing.T) {
	m, _ := newTestModel(100, 24)
	send(m, ipc.Event{Type: "chats", Chats: []ipc.Chat{chat("a", "A", 0), chat("b", "B", 0), chat("c", "C", 0)}})
	m.selectChat(1)
	send(m, ipc.Event{Type: "chats", Chats: []ipc.Chat{chat("c", "C", 0), chat("b", "B", 0), chat("a", "A", 0)}})
	if m.selectedKey() != "b" || m.selected != 1 {
		t.Fatalf("selected %q at %d, want b at 1", m.selectedKey(), m.selected)
	}
}

func TestSearchFiltersByEveryWord(t *testing.T) {
	m, _ := newTestModel(100, 24)
	a := chat("a", "Alice Smith", 0)
	a.Search = "alice smith 491"
	send(m, ipc.Event{Type: "chats", Chats: []ipc.Chat{a, chat("b", "Alice Jones", 0)}})
	press(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	typeText(m, "ali smi")
	if len(m.chats) != 1 || m.chats[0].ID != "a" {
		t.Fatalf("chats = %+v", m.chats)
	}
	press(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(m.chats) != 2 || m.focus != focusChats {
		t.Fatalf("after esc: %d chats, focus %d", len(m.chats), m.focus)
	}
}

func TestInputEditingAndSend(t *testing.T) {
	m, s := newTestModel(100, 24)
	openChat(m, []ipc.Message{msg("a", false, "hello")})
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // opens the chat, marks it read
	if m.focus != focusInput || m.chats[0].Unread != 0 {
		t.Fatalf("focus %d unread %d", m.focus, m.chats[0].Unread)
	}
	typeText(m, "hello wörld")
	press(m, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}) // deletes "wörld"
	if got := string(m.input); got != "hello " {
		t.Fatalf("after ctrl+w: %q", got)
	}
	press(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	typeText(m, "!")
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	reqs := s.requests(t)
	last := reqs[len(reqs)-1]
	if last.Cmd != "send" || last.Chat != "1" || last.Text != "hello! " {
		t.Fatalf("last request = %+v", last)
	}
	var marked bool
	for _, r := range reqs {
		marked = marked || r.Cmd == "mark_read" && r.Chat == "1"
	}
	if !marked {
		t.Fatal("opening the chat did not mark it read")
	}
	if len(m.input) != 0 {
		t.Fatalf("input not cleared: %q", string(m.input))
	}

	typeText(m, "/file C:\\pics\\cat.png")
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	reqs = s.requests(t)
	if r := reqs[len(reqs)-1]; r.Cmd != "send_file" || r.Path != `C:\pics\cat.png` {
		t.Fatalf("file request = %+v", r)
	}
}

func TestReplyReactEdit(t *testing.T) {
	m, s := newTestModel(100, 24)
	openChat(m, []ipc.Message{msg("a", false, "theirs"), msg("b", true, "mine")})
	m.focus = focusMessages

	press(m, tea.KeyPressMsg{Code: 'r', Text: "r"})
	if m.target != nil || !strings.Contains(m.status, "Select a message") {
		t.Fatalf("reply without selection: target %v status %q", m.target, m.status)
	}

	press(m, tea.KeyPressMsg{Code: 'k', Text: "k"}) // selects the last message
	if m.selID != "b" {
		t.Fatalf("selected %q", m.selID)
	}
	press(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !m.editing || string(m.input) != "mine" {
		t.Fatalf("edit state: editing %v input %q", m.editing, string(m.input))
	}
	typeText(m, "!")
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})

	m.focus = focusMessages
	press(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	press(m, tea.KeyPressMsg{Code: '+', Text: "+"})
	typeText(m, "👍")
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})

	reqs := s.requests(t)
	edit, react := reqs[len(reqs)-2], reqs[len(reqs)-1]
	if edit.Cmd != "edit" || edit.Msg != "b" || edit.Text != "mine!" {
		t.Fatalf("edit = %+v", edit)
	}
	if react.Cmd != "react" || react.Msg != "a" || react.Emoji != "👍" {
		t.Fatalf("react = %+v", react)
	}

	// Others' messages can't be edited.
	m.focus = focusMessages
	m.selID = "a"
	press(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if m.editing || !strings.Contains(m.status, "only edit your own") {
		t.Fatalf("editing %v status %q", m.editing, m.status)
	}
}

func TestMessageSelectionAndScroll(t *testing.T) {
	m, _ := newTestModel(100, 24)
	var msgs []ipc.Message
	for i := range 40 {
		msgs = append(msgs, msg(fmt.Sprint(i), false, "line"))
	}
	openChat(m, msgs)
	m.focus = focusMessages
	d := m.dims()

	if m.msgScroll != -1 {
		t.Fatalf("starts at %d, want the bottom (-1)", m.msgScroll)
	}
	press(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	if m.msgScroll != 0 {
		t.Fatalf("g: scroll %d", m.msgScroll)
	}
	press(m, tea.KeyPressMsg{Code: 'G', Text: "G"})
	if m.msgScroll != -1 {
		t.Fatalf("G: scroll %d", m.msgScroll)
	}
	// Selecting upwards from the bottom scrolls the selection into view.
	for range 30 {
		press(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	}
	lines, starts, _ := m.messageLines(d.msgInner)
	sel := -1
	for i, msg := range m.messages {
		if msg.ID == m.selID {
			sel = i
		}
	}
	off := m.msgScroll
	if off < 0 {
		off = max(len(lines)-d.rows, 0)
	}
	if sel < 0 || starts[sel] < off || starts[sel] >= off+d.rows {
		t.Fatalf("selected message %d starts at line %d, outside the window %d..%d", sel, starts[sel], off, off+d.rows)
	}
	// Moving down past the last message follows new messages again.
	for range 60 {
		press(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	if m.selID != "" || m.msgScroll != -1 {
		t.Fatalf("past the end: sel %q scroll %d", m.selID, m.msgScroll)
	}
	press(m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.msgScroll < 0 || m.msgScroll >= m.maxMsgScroll() {
		t.Fatalf("pgup: scroll %d, max %d", m.msgScroll, m.maxMsgScroll())
	}
}

func TestPasteBecomesOneLine(t *testing.T) {
	m, _ := newTestModel(100, 24)
	openChat(m, nil)
	m.focus = focusInput
	m.Update(tea.PasteMsg{Content: "a\r\nb\tc"})
	if got := string(m.input); got != "a b c" {
		t.Fatalf("input = %q", got)
	}
}

func TestQRScreen(t *testing.T) {
	m, _ := newTestModel(80, 24)
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{{ID: "wa", Name: "WhatsApp", PairingHelp: "Scan it:", QR: "█▀█\n▀▀▀"}}})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Link this device") || !strings.Contains(got, "█▀█") {
		t.Fatalf("qr view:\n%s", got)
	}
}

func longChat(b *testing.B) (*model, []ipc.Message) {
	m, _ := newTestModel(120, 40)
	var msgs []ipc.Message
	for i := range 2000 {
		msgs = append(msgs, msg(fmt.Sprint(i), i%3 == 0, strings.Repeat("some message text 日本語 ", 1+i%6)))
	}
	openChat(m, msgs)
	b.ResetTimer()
	return m, msgs
}

// Nothing changed since the last frame: a redraw from the timer tick.
func BenchmarkViewSteady(b *testing.B) {
	m, _ := longChat(b)
	for range b.N {
		_ = m.View()
	}
}

// Scrolling one line at a time with the wheel or PgUp.
func BenchmarkViewScroll(b *testing.B) {
	m, _ := longChat(b)
	for i := range b.N {
		m.scrollMessages(1 - 2*(i%2))
		_ = m.View()
	}
}

// Moving the message selection with j/k.
func BenchmarkViewSelect(b *testing.B) {
	m, _ := longChat(b)
	for i := range b.N {
		m.moveSelection(-1 + 2*(i%2))
		_ = m.View()
	}
}

// A new message arrives in a long chat.
func BenchmarkViewNewMessage(b *testing.B) {
	m, base := longChat(b)
	n := len(base)
	for i := range b.N {
		msgs := append(base[:n:n], msg(fmt.Sprintf("new%d", i), false, "just arrived"))
		send(m, ipc.Event{Type: "messages", Chat: "1", Messages: msgs})
		_ = m.View()
	}
}

// online is one connected service, which supports everything.
var online = []ipc.ProviderInfo{{ID: "wa", Name: "WhatsApp", Connected: true,
	Capabilities: provider.Capabilities{Reply: true, React: true, Edit: true, Files: true, ReadReceipts: true, Pin: true}}}

// A service that can only send text: the TUI refuses the rest itself, naming
// the service, and sends nothing to the backend.
func TestFeaturesTheServiceLacksAreRefused(t *testing.T) {
	m, out := newTestModel(100, 30)
	plain := []ipc.ProviderInfo{{ID: "plain", Name: "Plain", Connected: true}}
	send(m, ipc.Event{Type: "chats", Providers: plain, Chats: []ipc.Chat{{ID: "plain:1", Provider: "plain", Name: "Room", Search: "room"}}})
	send(m, ipc.Event{Type: "messages", Chat: "plain:1", Messages: []ipc.Message{msg("a", true, "mine")}})
	m.focus = focusMessages
	press(m, tea.KeyPressMsg{Code: 'k', Text: "k"}) // select the message

	for _, k := range []string{"e", "r", "+"} {
		m.status = ""
		press(m, tea.KeyPressMsg{Code: rune(k[0]), Text: k})
		if !strings.HasPrefix(m.status, "Plain does not support") || m.focus != focusMessages {
			t.Errorf("%q: status %q, focus %v; want a refusal and no input mode", k, m.status, m.focus)
		}
	}

	m.focus = focusInput
	m.input = []rune("/file /tmp/x")
	m.submit()
	if !strings.HasPrefix(m.status, "Plain does not support sending files") {
		t.Errorf("status after /file = %q", m.status)
	}
	if reqs := actions(out.requests(t)); len(reqs) != 0 {
		t.Fatalf("refused features must not reach the backend: %+v", reqs)
	}

	// Plain text still goes out.
	m.input = []rune("hello")
	m.submit()
	if reqs := actions(out.requests(t)); len(reqs) != 1 || reqs[0].Cmd != "send" || reqs[0].Chat != "plain:1" {
		t.Fatalf("requests = %+v", reqs)
	}
}

// With several services the header shows each, and names the ones that are down.
func TestHeaderShowsEveryService(t *testing.T) {
	m, _ := newTestModel(100, 24)
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{
		{ID: "wa", Name: "WhatsApp", Connected: true},
		{ID: "teams", Name: "Teams", LoggedOut: true},
	}})
	got := ansi.Strip(strings.SplitN(m.View().Content, "\n", 2)[0])
	for _, want := range []string{"WhatsApp", "Teams", "Teams: logged out: restart to link again"} {
		if !strings.Contains(got, want) {
			t.Errorf("header %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "WhatsApp:") {
		t.Errorf("an online service is not listed as a problem: %q", got)
	}
}

// actions drops the requests that only refresh the screen.
func actions(reqs []ipc.Request) []ipc.Request {
	var out []ipc.Request
	for _, r := range reqs {
		if r.Cmd != "chats" && r.Cmd != "messages" {
			out = append(out, r)
		}
	}
	return out
}

// Outside termica there is no image layer to clear: quitting just quits (it
// used to call itself forever).
func TestQuitWithoutImageLayer(t *testing.T) {
	m, _ := newTestModel(80, 24)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd == nil {
		t.Fatal("ctrl+c returned no command")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c did not quit: %T", cmd())
	}
}

// A provider that could not start says why, in the header.
func TestHeaderShowsWhyAServiceFailed(t *testing.T) {
	m, _ := newTestModel(120, 24)
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{
		{ID: "wa", Name: "WhatsApp", Connected: true},
		{ID: "teams", Name: "Teams", Error: "AADSTS700038: not a valid application identifier.\nTrace ID: abc"},
	}})
	got := ansi.Strip(strings.SplitN(m.View().Content, "\n", 2)[0])
	if !strings.Contains(got, "Teams: failed: AADSTS700038: not a valid application identifier.") || strings.Contains(got, "Trace ID") {
		t.Errorf("header = %q", got)
	}
}

// Two services waiting to be linked: Tab switches between their screens, so
// one never hides the other.
func TestLinkScreensCycle(t *testing.T) {
	m, _ := newTestModel(100, 30)
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{
		{ID: "wa", Name: "WhatsApp", PairingHelp: "Scan:", QR: "▄▄ WAQR"},
		{ID: "teams", Name: "Teams", PairingHelp: "Sign in:", QR: "https://microsoft.com/devicelogin\n\nCode:  ABCD"},
	}})
	screen := func() string { return ansi.Strip(m.View().Content) }
	if got := screen(); !strings.Contains(got, "to WhatsApp") || !strings.Contains(got, "1 of 2") {
		t.Fatalf("first screen:\n%s", got)
	}
	press(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := screen(); !strings.Contains(got, "to Teams") || !strings.Contains(got, "ABCD") || !strings.Contains(got, "2 of 2") {
		t.Fatalf("second screen:\n%s", got)
	}
	press(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := screen(); !strings.Contains(got, "to WhatsApp") {
		t.Fatalf("Tab must wrap around:\n%s", got)
	}
	// Once Teams is linked, WhatsApp is the only screen left.
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{
		{ID: "wa", Name: "WhatsApp", PairingHelp: "Scan:", QR: "▄▄ WAQR"},
		{ID: "teams", Name: "Teams", Connected: true},
	}})
	if got := screen(); !strings.Contains(got, "to WhatsApp") || strings.Contains(got, "of 2") {
		t.Fatalf("one pending service:\n%s", got)
	}
}

// With several services each chat carries its service's tag, and f narrows the
// list to one service at a time.
func TestServiceTagsAndFilter(t *testing.T) {
	m, _ := newTestModel(100, 30)
	wa := ipc.ProviderInfo{ID: "wa", Name: "WhatsApp", Tag: "W", Connected: true}
	teams := ipc.ProviderInfo{ID: "teams", Name: "Teams", Tag: "T", Connected: true}
	chats := []ipc.Chat{
		{ID: "wa:1", Provider: "wa", Name: "Alice", Search: "alice"},
		{ID: "teams:1", Provider: "teams", Name: "Bob", Search: "bob"},
		{ID: "wa:2", Provider: "wa", Name: "Carol", Search: "carol"},
	}
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{wa, teams}, Chats: chats})
	screen := func() string { return ansi.Strip(m.View().Content) }
	listed := func() string { // the names in the chat list, in order
		var names []string
		for _, c := range m.chats {
			names = append(names, c.Name)
		}
		return strings.Join(names, ",")
	}

	for i, l := range strings.Split(m.View().Content, "\n") { // tags must not break the layout
		if w := ansi.StringWidth(l); w != 100 {
			t.Fatalf("line %d is %d columns, want 100: %q", i, w, ansi.Strip(l))
		}
	}
	got := screen()
	for _, want := range []string{"[W] Alice", "[T] Bob", "[W] Carol", "f service"} {
		if !strings.Contains(got, want) {
			t.Errorf("list lacks %q:\n%s", want, got)
		}
	}

	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if got := screen(); listed() != "Alice,Carol" || !strings.Contains(got, "WhatsApp") || strings.Contains(got, "Bob") {
		t.Fatalf("first f must show WhatsApp only: %s\n%s", listed(), got)
	}
	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if got := screen(); listed() != "Bob" || !strings.Contains(got, "· Teams") || m.selectedKey() != "teams:1" {
		t.Fatalf("second f must show Teams only: %s\n%s", listed(), got)
	}
	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if listed() != "Alice,Bob,Carol" || m.filter != "" {
		t.Fatalf("third f must show everything again: %s", listed())
	}

	// The filter and the search work together, and the filter survives new data.
	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"}) // WhatsApp
	m.setSearch("a")
	if listed() != "Alice,Carol" {
		t.Errorf("search within WhatsApp: %s", listed())
	}
	m.setSearch("")
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{wa, teams}, Chats: chats})
	if listed() != "Alice,Carol" {
		t.Errorf("an update must keep the filter: %s", listed())
	}
	// A service that goes away takes its filter with it.
	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"}) // Teams
	send(m, ipc.Event{Type: "chats", Providers: []ipc.ProviderInfo{wa}, Chats: chats})
	if m.filter != "" || listed() != "Alice,Bob,Carol" {
		t.Errorf("filter = %q, list = %s", m.filter, listed())
	}
}

// With one service nothing needs telling apart: no tags, and f says so.
func TestNoTagsWithOneService(t *testing.T) {
	m, _ := newTestModel(100, 30)
	openChat(m, nil)
	got := ansi.Strip(m.View().Content)
	if strings.Contains(got, "[W]") || strings.Contains(got, "f service") {
		t.Errorf("a single service needs no tags or filter hint:\n%s", got)
	}
	press(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if m.filter != "" || !strings.Contains(m.status, "Only WhatsApp is connected") {
		t.Errorf("filter = %q, status = %q", m.filter, m.status)
	}
}

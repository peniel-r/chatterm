package main

import (
	"fmt"

	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/peniel-r/chatterm/internal/ipc"
)

func sameImages(a, b []tea.Image) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Key != y.Key || x.X != y.X || x.Y != y.Y || x.Width != y.Width || x.Height != y.Height ||
			x.Image != y.Image || (x.Clip == nil) != (y.Clip == nil) || x.Clip != nil && *x.Clip != *y.Clip {
			return false
		}
	}
	return true
}

// The cache must be invisible: after any sequence of changes, the frame is
// what a model with cold caches draws.
func TestCacheMatchesColdRender(t *testing.T) {
	path := writePNG(t, 400, 200)
	m, _ := newTestModel(100, 30)
	var msgs []ipc.Message
	for i := range 25 {
		msgs = append(msgs, msg(fmt.Sprint(i), i%2 == 0, fmt.Sprintf("message %d with some words to wrap around the pane edge", i)))
	}
	msgs[5].ImagePath = path
	msgs[8].Edits = []ipc.Version{{Content: "before", Time: "08:00"}}
	openChat(m, msgs)
	m.focus = focusMessages

	check := func(step string) {
		t.Helper()
		got := m.View()
		cold := *m
		cold.msgCache, cold.tr = nil, transcript{}
		want := cold.View()
		if got.Content != want.Content || !sameImages(got.Images, want.Images) {
			t.Fatalf("%s: cached frame differs from a cold render", step)
		}
	}
	apply := func(step string, f func()) {
		t.Helper()
		f()
		check(step)
	}

	check("initial")
	apply("select", func() { press(m, tea.KeyPressMsg{Code: 'k', Text: "k"}) })
	apply("select again", func() { press(m, tea.KeyPressMsg{Code: 'k', Text: "k"}) })
	apply("edit history", func() { press(m, tea.KeyPressMsg{Code: 'h', Text: "h"}) })
	apply("scroll", func() { m.scrollMessages(-7) })

	edited := append([]ipc.Message(nil), msgs...)
	edited[3].Content = "this one was edited and is now a good deal longer than it was before the edit"
	edited[3].Edits = []ipc.Version{{Content: msgs[3].Content, Time: "09:05"}}
	apply("edited message", func() { send(m, ipc.Event{Type: "messages", Chat: "1", Messages: edited}) })

	grown := append(append([]ipc.Message(nil), edited...), msg("new", false, "just arrived"))
	apply("new message", func() { send(m, ipc.Event{Type: "messages", Chat: "1", Messages: grown}) })

	deleted := append(append([]ipc.Message(nil), grown[:4]...), grown[5:]...)
	apply("message removed", func() { send(m, ipc.Event{Type: "messages", Chat: "1", Messages: deleted}) })

	apply("resize", func() { m.Update(tea.WindowSizeMsg{Width: 77, Height: 22}) })
	apply("cell size", func() { m.Update(tea.ImageSupportMsg{CellWidth: 8, CellHeight: 8}) })
	apply("history off", func() { press(m, tea.KeyPressMsg{Code: 'h', Text: "h"}) })
}

func TestRefetchWithoutChangesKeepsCache(t *testing.T) {
	m, _ := newTestModel(100, 30)
	msgs := []ipc.Message{msg("a", false, "one"), msg("b", true, "two")}
	openChat(m, msgs)
	m.View()
	version, cached := m.version, len(m.msgCache)

	send(m, ipc.Event{Type: "messages", Chat: "1", Messages: append([]ipc.Message(nil), msgs...)})
	if m.version != version || len(m.msgCache) != cached {
		t.Fatalf("version %d→%d, cache %d→%d after an identical refetch", version, m.version, cached, len(m.msgCache))
	}
	// Only the changed message is rendered again.
	changed := append([]ipc.Message(nil), msgs...)
	changed[1].Content = "two, edited"
	send(m, ipc.Event{Type: "messages", Chat: "1", Messages: changed})
	if _, ok := m.msgCache["a"]; !ok {
		t.Fatal("unchanged message dropped from the cache")
	}
	if _, ok := m.msgCache["b"]; ok {
		t.Fatal("changed message kept its old rendering")
	}
}

// An image that was not on disk yet is shown once a later refetch finds it.
func TestImageAppearsAfterRefetch(t *testing.T) {
	m, _ := newTestModel(100, 30)
	pic := msg("p", false, "")
	pic.ImagePath = filepath.Join(t.TempDir(), "late.png")
	msgs := []ipc.Message{pic}
	openChat(m, msgs)
	if len(m.View().Images) != 0 {
		t.Fatal("image shown before it exists")
	}

	data, err := os.ReadFile(writePNG(t, 120, 60))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pic.ImagePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	send(m, ipc.Event{Type: "messages", Chat: "1", Messages: append([]ipc.Message(nil), msgs...)})
	if len(m.View().Images) != 1 {
		t.Fatal("image still missing after the file appeared")
	}
}

func TestSwitchingChatsDropsCache(t *testing.T) {
	m, _ := newTestModel(100, 30)
	openChat(m, []ipc.Message{msg("a", false, "alice's message")})
	m.View()
	m.selectChat(1)
	if len(m.msgCache) != 0 || len(m.messages) != 0 {
		t.Fatalf("after switching: %d cached, %d messages", len(m.msgCache), len(m.messages))
	}
	send(m, ipc.Event{Type: "messages", Chat: "2", Messages: []ipc.Message{msg("a", false, "bob's message with the same ID")}})
	if got := m.View().Content; !contains(got, "bob's message") || contains(got, "alice's") {
		t.Fatalf("stale rendering after switching chats:\n%s", got)
	}
}

func contains(s, sub string) bool { return len(sub) > 0 && strings.Contains(ansi.Strip(s), sub) }

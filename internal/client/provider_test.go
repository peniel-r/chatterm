package client

import (
	"testing"

	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

func TestDisplayName(t *testing.T) {
	w := NewProvider(state.New(nil, nil, testLogger))
	cases := []struct {
		jid, name, want string
	}{
		{"491701234567@s.whatsapp.net", "Ruth", "Ruth"},
		{"491701234567@s.whatsapp.net", "491701234567", "+491701234567"},
		{"164810914304158@lid", "164810914304158", "Unknown contact"},
		{"4915227678271-1377032213@g.us", "4915227678271-1377032213", "Unnamed group"},
	}
	for _, tc := range cases {
		jid, _ := types.ParseJID(tc.jid)
		c := apptypes.ChatItem{ChatRef: chatRef(jid), Name: tc.name}
		if got := w.DisplayName(c); got != tc.want {
			t.Errorf("DisplayName(%s, %q) = %q, want %q", tc.jid, tc.name, got, tc.want)
		}
	}
}

func TestChatKeyRoundTrip(t *testing.T) {
	// A JID with a device part contains ':' itself.
	for _, raw := range []string{"491701234567@s.whatsapp.net", "491701234567:12@s.whatsapp.net", "4915-1377@g.us"} {
		jid, _ := types.ParseJID(raw)
		if got := jidOf(chatKey(jid)); got != jid {
			t.Errorf("jidOf(chatKey(%s)) = %s", jid, got)
		}
	}
	if !jidOf("discord:123").IsEmpty() || !jidOf("491701234567@s.whatsapp.net").IsEmpty() {
		t.Error("keys of other services or without a prefix are not WhatsApp chats")
	}
}

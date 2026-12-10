package client

import (
	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// WhatsApp is the WhatsApp provider.
type WhatsApp struct {
	s *state.AppState
}

var _ provider.Provider = (*WhatsApp)(nil)

// NewProvider returns the WhatsApp provider working on s.
func NewProvider(s *state.AppState) *WhatsApp {
	return &WhatsApp{s: s}
}

func (w *WhatsApp) ID() string   { return provider.WhatsApp }
func (w *WhatsApp) Name() string { return "WhatsApp" }

func (w *WhatsApp) Capabilities() provider.Capabilities {
	return provider.Capabilities{Reply: true, React: true, Edit: true, Files: true, ReadReceipts: true, Pin: true}
}

// DisplayName is the name shown for a chat. Chats without a known name show
// their phone number, or a label if not even that is known (LIDs are
// anonymous IDs, not phone numbers).
func (w *WhatsApp) DisplayName(c apptypes.ChatItem) string {
	switch {
	case state.HasRealName(c):
		return c.Name
	case c.IsGroup:
		return "Unnamed group"
	case jidOf(c.ID).Server == types.HiddenUserServer:
		return "Unknown contact"
	case c.Handle != "":
		return "+" + c.Handle
	}
	return c.Name
}

// SenderName is the name the user saved for the sender in their address book.
func (w *WhatsApp) SenderName(m apptypes.Message) string {
	return w.s.ContactName(senderJID(m.SenderID))
}

func (w *WhatsApp) SendMessage(chat, text string, replyTo *apptypes.Message) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return SendMessage(w.s, jid, text, replyTo)
}

func (w *WhatsApp) SendReaction(chat string, target apptypes.Message, emoji string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return SendReaction(w.s, jid, target, emoji)
}

func (w *WhatsApp) SendEdit(chat string, target apptypes.Message, text string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return SendEdit(w.s, jid, target, text)
}

func (w *WhatsApp) SendFile(chat, path string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return SendFile(w.s, jid, path)
}

func (w *WhatsApp) MarkRead(chat string, n int) {
	if jid, err := types.ParseJID(chat); err == nil {
		SendReadReceipts(w.s, jid, n)
	}
}

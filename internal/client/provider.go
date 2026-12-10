package client

import (
	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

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
	return w.contactName(senderJID(m.SenderID))
}

func (w *WhatsApp) SendMessage(chat, text string, replyTo *apptypes.Message) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return sendMessage(w, jid, text, replyTo)
}

func (w *WhatsApp) SendReaction(chat string, target apptypes.Message, emoji string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return sendReaction(w, jid, target, emoji)
}

func (w *WhatsApp) SendEdit(chat string, target apptypes.Message, text string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return sendEdit(w, jid, target, text)
}

func (w *WhatsApp) SendFile(chat, path string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	return sendFile(w, jid, path)
}

func (w *WhatsApp) MarkRead(chat string, n int) {
	if jid, err := types.ParseJID(chat); err == nil {
		sendReadReceipts(w, jid, n)
	}
}

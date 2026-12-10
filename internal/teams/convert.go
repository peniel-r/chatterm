package teams

import (
	"encoding/json"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/peniel-r/chatterm/internal/types"
)

var (
	reBreak      = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>|</tr>`)
	reEmoji      = regexp.MustCompile(`(?i)<emoji[^>]*\balt="([^"]*)"[^>]*>(?:</emoji>)?`)
	reMention    = regexp.MustCompile(`(?is)<at\b[^>]*>(.*?)</at>`)
	reImage      = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	reAttachment = regexp.MustCompile(`(?is)<attachment\b[^>]*>\s*</attachment>`)
	reTag        = regexp.MustCompile(`(?s)<[^>]*>`)
	reBlankLines = regexp.MustCompile(`\n{3,}`)
)

// htmlToText turns the HTML of a message body into the plain text the TUI
// shows: line breaks stay, mentions get an @, emoji their character, pictures
// become "[Image]".
func htmlToText(s string) string {
	s = reBreak.ReplaceAllString(s, "\n")
	s = reEmoji.ReplaceAllString(s, "$1")
	s = reMention.ReplaceAllString(s, "@$1")
	s = reImage.ReplaceAllString(s, "[Image]")
	s = reAttachment.ReplaceAllString(s, "")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = reBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// bodyText is the plain text of a body.
func bodyText(b itemBody) string {
	if strings.EqualFold(b.ContentType, "html") {
		return htmlToText(b.Content)
	}
	return strings.TrimSpace(b.Content)
}

// reactionEmoji maps the names older Graph versions use to the emoji.
var reactionEmoji = map[string]string{
	"like": "👍", "heart": "❤️", "laugh": "😆", "surprised": "😮", "sad": "🙁", "angry": "😠",
}

func emojiOf(reactionType string) string {
	if e, ok := reactionEmoji[reactionType]; ok {
		return e
	}
	return reactionType // newer Graph versions send the emoji itself
}

// senderOf is the sender's ID and display name.
func senderOf(from *identitySet) (id, name string) {
	switch {
	case from == nil:
		return "", "Unknown"
	case from.User != nil:
		return from.User.ID, from.User.DisplayName
	case from.Application != nil:
		return from.Application.ID, from.Application.DisplayName
	}
	return "", "Unknown"
}

// converted is a Graph message as the app stores it.
type converted struct {
	msg       types.Message
	reactions map[string]string // who ("me" or a user ID) → emoji
	deleted   bool
	edited    bool
}

// convert maps a Graph message to an app message. ok is false for messages
// there is nothing to show for: system events, empty bodies. me is the
// signed-in user's ID.
func convert(m chatMessage, me string) (c converted, ok bool) {
	if m.MessageType != "" && m.MessageType != "message" {
		return c, false
	}
	id, name := senderOf(m.From)
	fromMe := id != "" && id == me
	if fromMe {
		name = "You"
	}
	c.msg = types.Message{
		ID:        m.ID,
		Sender:    name,
		SenderID:  id,
		Timestamp: m.CreatedDateTime,
		FromMe:    fromMe,
	}
	c.deleted = m.DeletedDateTime != nil
	if c.deleted {
		return c, true // the content is gone; the app shows it as deleted
	}

	content := bodyText(m.Body)
	var files []string
	for _, a := range m.Attachments {
		switch a.ContentType {
		case "messageReference":
			c.msg.Quote = quoteOf(a)
		case "reference":
			files = append(files, "[File: "+a.Name+"]")
		}
	}
	if len(files) > 0 {
		content = strings.TrimSpace(content + "\n" + strings.Join(files, "\n"))
	}
	if content == "" {
		return c, false
	}
	c.msg.Content = content
	if m.LastEditedDateTime != nil {
		c.edited = true
		c.msg.EditedAt = *m.LastEditedDateTime
	}

	if len(m.Reactions) > 0 {
		c.reactions = map[string]string{}
		for _, r := range m.Reactions {
			who := "?"
			if r.User != nil && r.User.User != nil {
				who = r.User.User.ID
			}
			if who == me {
				who = "me"
			}
			c.reactions[who] = emojiOf(r.ReactionType)
		}
	}
	return c, true
}

// quoteOf is the "Sender: text" line of a reply's quoted message.
func quoteOf(a attachment) string {
	var ref struct {
		Preview string `json:"messagePreview"`
		Sender  struct {
			User *identity `json:"user"`
		} `json:"messageSender"`
	}
	if json.Unmarshal([]byte(a.Content), &ref) != nil || ref.Preview == "" {
		return ""
	}
	name := "Unknown"
	if ref.Sender.User != nil && ref.Sender.User.DisplayName != "" {
		name = ref.Sender.User.DisplayName
	}
	return name + ": " + strings.TrimSpace(ref.Preview)
}

// chatName is the name shown for a chat: its topic, else the other people in
// it. me is the signed-in user's ID.
func chatName(c chat, me string) string {
	if c.Topic != "" {
		return c.Topic
	}
	var others []string
	for _, m := range c.Members {
		if m.UserID != me && m.DisplayName != "" {
			others = append(others, m.DisplayName)
		}
	}
	switch {
	case len(others) == 0:
		return ""
	case len(others) <= 3:
		return strings.Join(others, ", ")
	}
	return strings.Join(others[:3], ", ") + ", +" + strconv.Itoa(len(others)-3)
}

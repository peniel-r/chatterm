package teams

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/types"
)

var t0 = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func user(id, name string) *identitySet {
	return &identitySet{User: &identity{ID: id, DisplayName: name}}
}

func msg(id string, at time.Duration, from *identitySet, html string) chatMessage {
	return chatMessage{ID: id, MessageType: "message", CreatedDateTime: t0.Add(at), LastModifiedDateTime: t0.Add(at),
		From: from, Body: itemBody{ContentType: "html", Content: html}}
}

const (
	chat1 = "19:one@unq.gbl.spaces"
	chat2 = "19:grp@thread.v2"
	key1  = "teams:" + chat1
)

var (
	me   = user("me-id", "Me Myself")
	dana = user("dana-id", "Dana Lee")
)

// seed gives the fake a 1:1 chat with some history, a group chat and a hidden chat.
func seed(f *fakeMicrosoft) {
	f.update(func() {
		var hidden chat
		hidden.ID, hidden.ChatType = "19:hidden@thread.v2", "group"
		hidden.Viewpoint.IsHidden = true
		var one, grp chat
		one.ID, one.ChatType = chat1, "oneOnOne"
		one.Members = []member{{DisplayName: "Me Myself", UserID: "me-id", Email: "me@x.com"}, {DisplayName: "Dana Lee", UserID: "dana-id", Email: "dana@x.com"}}
		one.Viewpoint.LastMessageReadDateTime = t0.Add(time.Minute)
		one.LastMessagePreview = &messagePreview{ID: "m5", CreatedDateTime: t0.Add(6 * time.Minute), Body: itemBody{ContentType: "text", Content: "ignored: deleted"}, IsDeleted: true}
		grp.ID, grp.ChatType, grp.Topic = chat2, "group", "Project X"
		grp.LastMessagePreview = &messagePreview{ID: "g1", CreatedDateTime: t0.Add(-time.Hour), Body: itemBody{ContentType: "text", Content: "kickoff   notes"}}
		f.chats = []chat{one, grp, hidden}

		reply := msg("m4", 5*time.Minute, dana, `<attachment id="m3"></attachment>sure`)
		reply.Attachments = []attachment{{ID: "m3", ContentType: "messageReference",
			Content: `{"messageId":"m3","messagePreview":"lunch?","messageSender":{"user":{"id":"dana-id","displayName":"Dana Lee"}}}`}}
		liked := msg("m3", 2*time.Minute, dana, "<p>lunch?</p>")
		liked.Reactions = []reaction{
			{ReactionType: "heart", User: &struct {
				User *identity `json:"user"`
			}{&identity{ID: "me-id"}}},
			{ReactionType: "👍", User: &struct {
				User *identity `json:"user"`
			}{&identity{ID: "dana-id"}}},
		}
		deleted := msg("m5", 6*time.Minute, dana, "")
		del := t0.Add(7 * time.Minute)
		deleted.DeletedDateTime, deleted.LastModifiedDateTime = &del, del
		system := msg("m6", 8*time.Minute, nil, "<systemEventMessage/>")
		system.MessageType = "systemEventMessage"
		f.messages[chat1] = []chatMessage{
			msg("m1", 0, dana, `<p>Hello <at id="0">Me</at> &amp; welcome<br>second line</p>`),
			msg("m2", time.Minute, me, "hi there"),
			liked, reply, deleted, system,
		}
		f.messages[chat2] = []chatMessage{msg("g1", -time.Hour, dana, "kickoff notes")}
	})
}

func chatOf(t *testing.T, tm *Teams, key string) types.ChatItem {
	t.Helper()
	c, ok := tm.s.Chat(key)
	if !ok {
		t.Fatalf("chat %s is missing", key)
	}
	return c
}

func byID(msgs []types.Message, id string) (types.Message, bool) {
	for _, m := range msgs {
		if m.ID == id {
			return m, true
		}
	}
	return types.Message{}, false
}

// First start: the user is shown a code to enter, the provider signs in when it
// was, and the chats and their history appear in the app state.
func TestSignInAndInitialSync(t *testing.T) {
	f := newFake(t)
	seed(f)
	f.pendingPolls = 2
	s := newState(t)
	tm := New(s, f.config(t))
	t.Cleanup(tm.Stop)

	started := make(chan error, 1)
	go func() { started <- tm.Start(context.Background(), readyHost{}) }()
	waitFor(t, "the sign-in code", func() bool { return strings.Contains(s.Status("teams").QR, "ABCD-1234") })
	if qr := s.Status("teams").QR; !strings.Contains(qr, "https://microsoft.com/devicelogin") {
		t.Errorf("the user must be told where to enter the code: %q", qr)
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if st := s.Status("teams"); !st.Connected || st.QR != "" || st.LoggedOut {
		t.Fatalf("status after sign-in = %+v", st)
	}
	if _, err := os.Stat(tm.cfg.TokenFile); err != nil {
		t.Errorf("the session was not saved: %v", err)
	}
	if tm.me.tenant != "tenant-1" || tm.me.id != "me-id" {
		t.Errorf("me = %+v", tm.me)
	}

	// Chats: named after the other person or the topic; the hidden one is left out.
	if got := len(s.ChatList()); got != 2 {
		t.Fatalf("%d chats, want 2: %+v", got, s.ChatList())
	}
	one := chatOf(t, tm, key1)
	if one.Name != "Dana Lee" || one.IsGroup || one.Handle != "dana@x.com" {
		t.Errorf("1:1 chat = %+v", one)
	}
	if grp := chatOf(t, tm, "teams:"+chat2); grp.Name != "Project X" || !grp.IsGroup || grp.LastMsg != "kickoff notes" {
		t.Errorf("group chat = %+v", grp)
	}

	// Messages arrive with the backfill.
	waitFor(t, "the history", func() bool { return len(s.Messages(key1)) >= 5 })
	msgs := s.Messages(key1)
	if len(msgs) != 5 { // the system event is not a message
		t.Fatalf("%d messages: %+v", len(msgs), msgs)
	}
	m1, _ := byID(msgs, "m1")
	if m1.Content != "Hello @Me & welcome\nsecond line" || m1.Sender != "Dana Lee" || m1.FromMe {
		t.Errorf("html body = %+v", m1)
	}
	if m2, _ := byID(msgs, "m2"); !m2.FromMe || m2.Sender != "You" || m2.SenderID != "me-id" {
		t.Errorf("own message = %+v", m2)
	}
	if m3, _ := byID(msgs, "m3"); m3.Reactions["me"] != "❤️" || m3.Reactions["dana-id"] != "👍" {
		t.Errorf("reactions = %+v", m3.Reactions)
	}
	if m4, _ := byID(msgs, "m4"); m4.Content != "sure" || m4.Quote != "Dana Lee: lunch?" {
		t.Errorf("reply = %+v", m4)
	}
	if m5, _ := byID(msgs, "m5"); !m5.Deleted {
		t.Errorf("deleted message = %+v", m5)
	}
	// Unread: the incoming messages after the time the chat was read; the deleted one is not counted.
	if got := chatOf(t, tm, key1).Unread; got != 2 {
		t.Errorf("unread = %d, want 2", got)
	}
}

// New messages, edits and reactions on older messages are found by polling.
func TestPollingFindsChanges(t *testing.T) {
	f := newFake(t)
	seed(f)
	s := newState(t)
	tm := New(s, f.config(t))
	// A saved session: no sign-in.
	os.WriteFile(tm.cfg.TokenFile, []byte(`{"access_token":"","refresh_token":"saved","expires_at":"2000-01-01T00:00:00Z"}`), 0o600)
	if err := tm.Start(context.Background(), readyHost{}); err != nil {
		t.Fatal(err)
	}
	defer tm.Stop()
	waitFor(t, "the history", func() bool { return len(s.Messages(key1)) == 5 })
	before := chatOf(t, tm, key1).Unread

	f.update(func() {
		// A new message from Dana; the chat's preview moves.
		f.messages[chat1] = append(f.messages[chat1], msg("m7", 10*time.Minute, dana, "<p>are you there?</p>"))
		f.chats[0].LastMessagePreview = &messagePreview{ID: "m7", CreatedDateTime: t0.Add(10 * time.Minute), Body: itemBody{ContentType: "html", Content: "<p>are you there?</p>"}}
		// An edit of Me's message and a reaction on Dana's first one: neither moves the preview.
		for i, m := range f.messages[chat1] {
			switch m.ID {
			case "m2":
				at := t0.Add(11 * time.Minute)
				m.Body.Content, m.LastEditedDateTime, m.LastModifiedDateTime = "hi there!", &at, at
			case "m1":
				m.LastModifiedDateTime = t0.Add(12 * time.Minute)
				m.Reactions = []reaction{{ReactionType: "like", User: &struct {
					User *identity `json:"user"`
				}{&identity{ID: "dana-id"}}}}
			}
			f.messages[chat1][i] = m
		}
	})
	waitFor(t, "the new message", func() bool { _, ok := byID(s.Messages(key1), "m7"); return ok })
	waitFor(t, "the edit", func() bool { m, _ := byID(s.Messages(key1), "m2"); return m.Content == "hi there!" })
	waitFor(t, "the reaction", func() bool { m, _ := byID(s.Messages(key1), "m1"); return m.Reactions["dana-id"] == "👍" })

	m2, _ := byID(s.Messages(key1), "m2")
	if len(m2.Edits) != 1 || m2.Edits[0].Content != "hi there" {
		t.Errorf("the earlier version must be kept: %+v", m2.Edits)
	}
	if got := chatOf(t, tm, key1); got.Unread != before+1 || got.LastMsg != "are you there?" {
		t.Errorf("chat = %+v, want one more unread and the new last message", got)
	}
	// Reading the same messages again must not count them twice.
	time.Sleep(100 * time.Millisecond)
	if got := chatOf(t, tm, key1).Unread; got != before+1 {
		t.Errorf("unread = %d after more polls, want %d", got, before+1)
	}

	// A reaction taken away disappears.
	f.update(func() {
		for i, m := range f.messages[chat1] {
			if m.ID == "m1" {
				m.Reactions, m.LastModifiedDateTime = nil, t0.Add(13*time.Minute)
				f.messages[chat1][i] = m
			}
		}
	})
	waitFor(t, "the reaction to go", func() bool { m, _ := byID(s.Messages(key1), "m1"); return len(m.Reactions) == 0 })
}

// A saved session signs in without showing a code.
func TestSavedSessionIsReused(t *testing.T) {
	f := newFake(t)
	seed(f)
	s := newState(t)
	cfg := f.config(t)
	os.WriteFile(cfg.TokenFile, []byte(`{"access_token":"","refresh_token":"saved","expires_at":"2000-01-01T00:00:00Z"}`), 0o600)
	tm := start(t, s, cfg)
	f.update(func() {
		if f.deviceCodes != 0 || f.refreshes == 0 {
			t.Errorf("device codes = %d, refreshes = %d: the saved session must be refreshed, not replaced", f.deviceCodes, f.refreshes)
		}
	})
	if !s.Status("teams").Connected || tm.me.name != "Me Myself" {
		t.Errorf("status = %+v", s.Status("teams"))
	}
}

// A saved session Microsoft no longer accepts is replaced by a new sign-in.
func TestRevokedSavedSessionSignsInAgain(t *testing.T) {
	f := newFake(t)
	seed(f)
	f.refreshError = "invalid_grant"
	s := newState(t)
	cfg := f.config(t)
	os.WriteFile(cfg.TokenFile, []byte(`{"access_token":"","refresh_token":"old","expires_at":"2000-01-01T00:00:00Z"}`), 0o600)
	start(t, s, cfg)
	f.update(func() {
		if f.deviceCodes != 1 {
			t.Errorf("device codes = %d, want a new sign-in", f.deviceCodes)
		}
	})
}

// When Microsoft ends the session while running, the provider reports it as a
// logout and forgets the saved session, so the next start signs in again.
func TestSessionEndedWhileRunning(t *testing.T) {
	f := newFake(t)
	seed(f)
	s := newState(t)
	cfg := f.config(t)
	os.WriteFile(cfg.TokenFile, []byte(`{"access_token":"","refresh_token":"saved","expires_at":"2000-01-01T00:00:00Z"}`), 0o600)
	tm := start(t, s, cfg)

	f.update(func() { f.revoked = true })
	select {
	case <-tm.LoggedOut():
	case <-time.After(5 * time.Second):
		t.Fatal("the logout was not noticed")
	}
	if st := s.Status("teams"); !st.LoggedOut || st.Connected {
		t.Errorf("status = %+v", st)
	}
	if _, err := os.Stat(cfg.TokenFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the saved session must be removed: %v", err)
	}
}

// Everything the TUI can ask for goes to the right Graph endpoint.
func TestActions(t *testing.T) {
	f := newFake(t)
	seed(f)
	s := newState(t)
	cfg := f.config(t)
	os.WriteFile(cfg.TokenFile, []byte(`{"access_token":"","refresh_token":"saved","expires_at":"2000-01-01T00:00:00Z"}`), 0o600)
	tm := start(t, s, cfg)
	waitFor(t, "the history", func() bool { return len(s.Messages(key1)) == 5 })
	m4, _ := byID(s.Messages(key1), "m4")

	last := func() call {
		calls := f.callLog()
		if len(calls) == 0 {
			t.Fatal("no request reached Graph")
		}
		return calls[len(calls)-1]
	}
	body := func(c call, keys ...string) any {
		var v any = c.Body
		for _, k := range keys {
			v = v.(map[string]any)[k]
		}
		return v
	}

	if err := tm.SendMessage(chat1, "on my way", nil); err != nil {
		t.Fatal(err)
	}
	if c := last(); c.Method != "POST" || c.Path != "/chats/"+chat1+"/messages" || body(c, "body", "content") != "on my way" || body(c, "body", "contentType") != "text" {
		t.Errorf("send = %+v", c)
	}
	if sent, ok := byID(s.Messages(key1), "sent-1"); !ok || !sent.FromMe || sent.Content != "on my way" {
		t.Errorf("the sent message must show at once: %+v", sent)
	}
	if got := chatOf(t, tm, key1).LastMsg; got != "on my way" {
		t.Errorf("last message = %q", got)
	}

	if err := tm.SendMessage(chat1, "yes!", &m4); err != nil {
		t.Fatal(err)
	}
	c := last()
	if c.Path != "/chats/"+chat1+"/messages/replyWithQuote" || body(c, "replyMessage", "body", "content") != "yes!" ||
		body(c, "messageIds").([]any)[0] != "m4" {
		t.Errorf("reply = %+v", c)
	}

	own, _ := byID(s.Messages(key1), "m2")
	if err := tm.SendEdit(chat1, own, "hi there, edited"); err != nil {
		t.Fatal(err)
	}
	if c := last(); c.Method != "PATCH" || c.Path != "/chats/"+chat1+"/messages/m2" || body(c, "body", "content") != "hi there, edited" {
		t.Errorf("edit = %+v", c)
	}
	if m, _ := byID(s.Messages(key1), "m2"); m.Content != "hi there, edited" {
		t.Errorf("the edit must show at once: %+v", m)
	}
	if err := tm.SendEdit(chat1, m4, "x"); err == nil {
		t.Error("another person's message can not be edited")
	}

	if err := tm.SendReaction(chat1, m4, "🎉"); err != nil {
		t.Fatal(err)
	}
	if c := last(); c.Path != "/chats/"+chat1+"/messages/m4/setReaction" || body(c, "reactionType") != "🎉" {
		t.Errorf("react = %+v", c)
	}
	m3, _ := byID(s.Messages(key1), "m3") // carries my ❤️
	if err := tm.SendReaction(chat1, m3, ""); err != nil {
		t.Fatal(err)
	}
	if c := last(); c.Path != "/chats/"+chat1+"/messages/m3/unsetReaction" || body(c, "reactionType") != "❤️" {
		t.Errorf("unreact must name the reaction to remove: %+v", c)
	}
	if err := tm.SendReaction(chat1, m4, ""); err == nil {
		t.Error("removing a reaction that was never set must fail")
	}

	tm.MarkRead(chat1, 2)
	waitFor(t, "markChatReadForUser", func() bool { return last().Path == "/chats/"+chat1+"/markChatReadForUser" })
	if c := last(); body(c, "user", "id") != "me-id" || body(c, "user", "tenantId") != "tenant-1" {
		t.Errorf("mark read = %+v", c)
	}
	n := len(f.callLog())
	tm.s.SetReadReceipts(false)
	tm.MarkRead(chat1, 2)
	time.Sleep(50 * time.Millisecond)
	if len(f.callLog()) != n {
		t.Error("with read receipts off nothing must be sent")
	}

	if err := tm.SendFile(chat1, "x.png"); err == nil {
		t.Error("files are not supported yet")
	}
}

// A throttled request is repeated after the wait Graph asks for.
func TestThrottledRequestIsRetried(t *testing.T) {
	f := newFake(t)
	f.update(func() { f.throttleFirst = true })
	cfg := f.config(t).withDefaults()
	au := newAuthenticator(cfg)
	au.tok = tokens{Access: jwt(1), Refresh: "r", Expires: time.Now().Add(time.Hour)}
	g := &graph{base: cfg.GraphURL, http: cfg.HTTP, auth: au}
	var me identity
	if err := g.do(context.Background(), "GET", "/me", nil, &me); err != nil || me.ID != "me-id" {
		t.Fatalf("me = %+v, err = %v", me, err)
	}
}

// Links in a Graph answer are only followed inside Graph: the token goes with them.
func TestForeignLinkIsRefused(t *testing.T) {
	cfg := Config{}.withDefaults()
	au := newAuthenticator(cfg)
	au.tok = tokens{Access: "a", Expires: time.Now().Add(time.Hour)}
	g := &graph{base: cfg.GraphURL, http: cfg.HTTP, auth: au}
	if err := g.do(context.Background(), "GET", "https://evil.example/steal", nil, nil); err == nil {
		t.Fatal("a link outside Graph was followed")
	}
}

func TestHTMLToText(t *testing.T) {
	for in, want := range map[string]string{
		"<p>one</p><p>two</p>":         "one\ntwo",
		"a<br>b<br/>c":                 "a\nb\nc",
		`hi <at id="0">Ana Ruiz</at>!`: "hi @Ana Ruiz!",
		`ok <emoji id="smile" alt="😀" title="Smile"></emoji>`:     "ok 😀",
		`<img src="https://x/hostedContents/1/$value" alt="pic">`: "[Image]",
		`<attachment id="1"></attachment>text`:                    "text",
		"Tom &amp; Jerry&nbsp;&lt;3":                              "Tom & Jerry <3",
		"<p>a</p><p></p><p></p><p></p><p>b</p>":                   "a\n\nb",
	} {
		if got := htmlToText(in); got != want {
			t.Errorf("htmlToText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChatName(t *testing.T) {
	mk := func(topic string, names ...string) chat {
		c := chat{Topic: topic}
		c.Members = append(c.Members, member{UserID: "me", DisplayName: "Me"})
		for i, n := range names {
			c.Members = append(c.Members, member{UserID: string(rune('a' + i)), DisplayName: n})
		}
		return c
	}
	for _, tc := range []struct {
		c    chat
		want string
	}{
		{mk("Project X", "Ann"), "Project X"},
		{mk("", "Ann"), "Ann"},
		{mk("", "Ann", "Bo", "Cy"), "Ann, Bo, Cy"},
		{mk("", "Ann", "Bo", "Cy", "Di", "Ed"), "Ann, Bo, Cy, +2"},
		{mk(""), ""},
	} {
		if got := chatName(tc.c, "me"); got != tc.want {
			t.Errorf("chatName = %q, want %q", got, tc.want)
		}
	}
}

func TestConvertSkipsWhatHasNothingToShow(t *testing.T) {
	system := msg("s", 0, nil, "x")
	system.MessageType = "systemEventMessage"
	if _, ok := convert(system, "me-id"); ok {
		t.Error("system events are not messages")
	}
	if _, ok := convert(msg("e", 0, dana, "<p> </p>"), "me-id"); ok {
		t.Error("an empty message is not shown")
	}
	file := msg("f", 0, dana, "")
	file.Attachments = []attachment{{ContentType: "reference", Name: "plan.pdf"}}
	if c, ok := convert(file, "me-id"); !ok || c.msg.Content != "[File: plan.pdf]" {
		t.Errorf("a file shows its name: %+v", c)
	}
}

func TestEnabledOnlyWithClientID(t *testing.T) {
	t.Setenv("CHATTERM_TEAMS_CLIENT_ID", "")
	if _, ok := ConfigFromEnv(); ok {
		t.Error("Teams must be off without a client ID")
	}
	t.Setenv("CHATTERM_TEAMS_CLIENT_ID", "abc")
	t.Setenv("CHATTERM_TEAMS_TENANT", "contoso.com")
	if cfg, ok := ConfigFromEnv(); !ok || cfg.ClientID != "abc" || cfg.Tenant != "contoso.com" {
		t.Errorf("cfg = %+v, ok = %v", cfg, ok)
	}
	var _ provider.Provider = New(newState(t), Config{ClientID: "abc"})
}

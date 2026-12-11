package main

import (
	"fmt"
	"image"
	"reflect"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/peniel-r/chatterm/internal/ipc"
)

var (
	cGreen   = lipgloss.Color("#25D366")
	cBorder  = lipgloss.Color("#2A3942")
	cText    = lipgloss.Color("#E9EDEF")
	cMuted   = lipgloss.Color("#8696A0")
	cMyBg    = lipgloss.Color("#005C4B")
	cTheirBg = lipgloss.Color("#202C33")
	cUnread  = lipgloss.Color("#00A884")
	cDeleted = lipgloss.Color("#F15C6D")
	cSelBg   = lipgloss.Color("#2A3942")
	cDateBg  = lipgloss.Color("#182229")

	senderColors = []lipgloss.Style{}

	sMuted   = lipgloss.NewStyle().Foreground(cMuted)
	sHint    = lipgloss.NewStyle().Foreground(cMuted).Italic(true)
	sAccent  = lipgloss.NewStyle().Foreground(cGreen)
	sTitle   = lipgloss.NewStyle().Foreground(cGreen).Bold(true)
	sDivider = lipgloss.NewStyle().Foreground(cBorder)
	sText    = lipgloss.NewStyle().Foreground(cText)
)

func init() {
	for _, c := range []string{"#53BDEB", "#FF8F6B", "#A5B337", "#E26AB6", "#FFD279", "#7F66FF", "#25D366", "#FC9775"} {
		senderColors = append(senderColors, lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Bold(true))
	}
}

// senderStyle is a stable colour per sender (FNV-1a).
func senderStyle(name string) lipgloss.Style {
	h := uint32(2166136261)
	for i := 0; i < len(name); i++ {
		h = (h ^ uint32(name[i])) * 16777619
	}
	return senderColors[int(h)%len(senderColors)]
}

func width(s string) int { return ansi.StringWidth(s) }

// pad cuts s to w columns or pads it with spaces to w.
func pad(s string, w int) string {
	if sw := width(s); sw > w {
		return ansi.Truncate(s, w, "")
	} else {
		return s + strings.Repeat(" ", w-sw)
	}
}

// fit makes lines exactly w columns wide and rows high.
func fit(lines []string, w, rows int) string {
	out := make([]string, rows)
	for i := range out {
		if i < len(lines) {
			out[i] = pad(lines[i], w)
		} else {
			out[i] = strings.Repeat(" ", w)
		}
	}
	return strings.Join(out, "\n")
}

// panel draws a rounded border around lines, green when active. The result
// is w+2 columns and rows+2 lines.
func panel(lines []string, w, rows int, active bool) string {
	c := cBorder
	if active {
		c = cGreen
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(c).
		Render(fit(lines, w, rows))
}

func (m *model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "Chatterm"
	if m.w < minWidth || m.h < minHeight {
		v.Content = fmt.Sprintf("Terminal too small (%dx%d). Please resize.", m.w, m.h)
		return v
	}
	if p, ok := m.pairing(); ok {
		v.Content = m.qrView(p)
		return v
	}

	d := m.dims()
	paneRows := d.rows + 2
	chat := panel(m.chatList(chatInner, d.rows), chatInner, paneRows, m.focus == focusChats || m.focus == focusSearch)
	msgLines, images := m.messagePane(d.msgInner, d.rows)
	msgs := panel(msgLines, d.msgInner, paneRows, m.focus == focusMessages)
	main := lipgloss.JoinHorizontal(lipgloss.Top, chat, msgs)

	inputLine, curX := m.inputLine(m.w - 2)
	input := panel([]string{inputLine}, m.w-2, 1, m.focus == focusInput)

	v.Content = strings.Join([]string{m.header(), main, input, m.statusLine()}, "\n")
	if m.direct == nil { // otherwise the layer draws them
		v.Images = images
	}
	switch m.focus {
	case focusInput:
		v.Cursor = tea.NewCursor(1+curX, m.h-3)
	case focusSearch:
		v.Cursor = tea.NewCursor(1+width("/ ")+width(m.shownSearch(chatInner)), 2)
	}
	return v
}

func (m *model) qrView(p ipc.ProviderInfo) string {
	var b strings.Builder
	b.WriteString(sTitle.Render("Link this device to "+p.Name) + "\n\n")
	b.WriteString(p.PairingHelp + "\n\n")
	b.WriteString(p.QR)
	hint := "q to quit"
	if n := len(m.pending()); n > 1 {
		hint = fmt.Sprintf("tab: next service (%d of %d) · q to quit", m.pairIdx%n+1, n)
	}
	b.WriteString("\n" + sHint.Render(hint))
	return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, b.String())
}

func (m *model) header() string {
	bg := lipgloss.NewStyle().Background(cTheirBg)
	// One " ◉ Name" per service, green while it is online. On the right,
	// what is wrong, or "online" if nothing is.
	left, leftWidth := "", 0
	var problems []string
	for _, p := range m.providers {
		color := cGreen
		if p.LoggedOut || !p.Connected {
			color = cDeleted
			problems = append(problems, serviceStatus(p, len(m.providers) > 1))
		}
		name := " ◉ " + p.Name
		left += bg.Foreground(color).Bold(true).Render(name)
		leftWidth += width(name)
	}
	right, color := " ● online ", cGreen
	switch {
	case len(m.providers) == 0:
		left, leftWidth = bg.Foreground(cGreen).Bold(true).Render(" ◉ Chatterm"), width(" ◉ Chatterm")
		right, color = " ● offline ", cDeleted
	case len(problems) > 0:
		right, color = " ● "+strings.Join(problems, ", ")+" ", cDeleted
	}
	gap := max(m.w-leftWidth-width(right), 0)
	return left + bg.Render(strings.Repeat(" ", gap)) + bg.Foreground(color).Render(right)
}

// ── Chat list ─────────────────────────────────────────────────────────────

func (m *model) shownSearch(w int) string {
	count := fmt.Sprintf(" %d", len(m.chats))
	return trunc(m.search, max(w-4-width(count), 1))
}

func (m *model) chatList(w, rows int) []string {
	lines := []string{m.chatTitle(w), sDivider.Render(strings.Repeat("─", w))}
	end := min(m.chatScroll+rows, len(m.chats))
	for i := m.chatScroll; i < end; i++ {
		lines = append(lines, chatRow(m.chats[i], m.tagOf(m.chats[i]), w, i == m.selected))
	}
	if len(m.chats) == 0 {
		if m.filter != "" && m.search == "" {
			p, _ := m.service(m.filter)
			lines = append(lines, sHint.Render("No "+p.Name+" chats yet."))
		} else if m.search == "" {
			lines = append(lines, sHint.Render("No chats yet – waiting for messages…"))
		} else {
			lines = append(lines, sHint.Render("No chat matches."))
		}
	}
	return lines
}

// chatTitle is the search bar while searching or filtering, the panel title otherwise.
func (m *model) chatTitle(w int) string {
	if m.focus != focusSearch && m.search == "" {
		switch p, ok := m.service(m.filter); {
		case ok:
			return sTitle.Render("Chats") + sMuted.Render(" · "+p.Name+"  f next")
		case len(m.providers) > 1:
			return sTitle.Render("Chats") + sMuted.Render("  / search  f service")
		}
		return sTitle.Render("Chats") + sMuted.Render("  / to search")
	}
	count := fmt.Sprintf(" %d", len(m.chats))
	if p, ok := m.service(m.filter); ok {
		count += " " + strings.TrimSpace(m.tagOf(ipc.Chat{Provider: p.ID})) // the service the search is limited to
	}
	return sTitle.Render("/ ") + m.shownSearch(w) + sMuted.Render(count)
}

// chatRow is one chat list line: "▌ 📌 Name    3  15:04".
func chatRow(c ipc.Chat, tag string, w int, selected bool) string {
	fill := lipgloss.NewStyle()
	if selected {
		fill = fill.Background(cSelBg)
	}
	var right strings.Builder
	if c.Unread > 0 {
		right.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#111B21")).Background(cUnread).Bold(true).
			Render(fmt.Sprintf(" %d ", c.Unread)))
		right.WriteString(fill.Render(" "))
	}
	right.WriteString(fill.Foreground(cMuted).Render(c.Time))
	right.WriteString(fill.Render(" "))
	rightW := width(right.String())

	pin := ""
	if c.Pinned {
		pin = "📌 "
	}
	tagW := width(tag)
	label := trunc(pin+c.Name, max(w-3-rightW-tagW, 1))
	gap := max(w-2-tagW-width(label)-rightW, 1)
	name := fill.Foreground(cText)
	bar := " "
	if selected {
		name = name.Bold(true)
		bar = fill.Foreground(cGreen).Render("▌")
	}
	return bar + fill.Render(" ") + fill.Foreground(cMuted).Render(tag) + name.Render(label) + fill.Render(strings.Repeat(" ", gap)) + right.String()
}

// ── Messages ──────────────────────────────────────────────────────────────

// placement is where an image sits in the message lines.
type placement struct {
	line, col, cols, rows int
	path                  string
	img                   image.Image
}

// Screen position of the message pane's first content row: header, top
// border, then the title and divider rows.
const (
	msgX    = chatInner + 3
	msgTopY = 4
)

// messagePane renders the title and the visible message lines, and the
// images in them, clipped to the pane.
func (m *model) messagePane(w, rows int) ([]string, []tea.Image) {
	title := "Select a chat"
	if c, ok := m.selectedChat(); ok {
		title = c.Name
		if c.IsGroup {
			title += " (group)"
		}
	}
	out := []string{sTitle.Render(trunc(title, w)), sDivider.Render(strings.Repeat("─", w))}
	if _, ok := m.selectedChat(); !ok {
		return append(out, sHint.Render("Use ↑/↓ to navigate the list, Enter or Tab to open a chat.")), nil
	}
	lines, _, places := m.messageLines(w)
	if len(lines) == 0 {
		return append(out, sHint.Render("No messages yet. Type below and press Enter.")), nil
	}

	total := len(lines)
	maxOff := max(total-rows, 0)
	off := maxOff
	if m.msgScroll >= 0 {
		off = min(m.msgScroll, maxOff)
	}
	end := min(off+rows, total)
	out = append(out, lines[off:end]...)
	// Show that there is more below when scrolled up.
	if off < maxOff {
		out[len(out)-1] = sHint.Render(fmt.Sprintf("  ↓ %d more lines (G to jump to bottom)", maxOff-off))
		end--
	}

	// Images may be cut off: Clip keeps them inside the visible rows.
	clip := image.Rect(msgX, msgTopY, msgX+w, msgTopY+(end-off))
	var images []tea.Image
	for _, p := range places {
		if p.line+p.rows <= off || p.line >= end {
			continue
		}
		images = append(images, tea.Image{
			Image: p.img, Key: p.path,
			X: msgX + p.col, Y: msgTopY + p.line - off,
			Width: p.cols, Height: p.rows,
			Clip: &clip,
		})
	}
	return out, images
}

// renderKey is everything besides a message itself that changes how it renders.
type renderKey struct {
	w, rows   int // pane width; pane rows, which cap an image's height
	showEdits bool
	support   tea.ImageSupportMsg // cell size: image boxes depend on it
}

type msgKey struct {
	renderKey
	selected, group bool
}

// renderedMsg is one message's lines; place.line is relative to them.
type renderedMsg struct {
	key   msgKey
	lines []string
	place *placement
}

type transcriptKey struct {
	renderKey
	selID   string
	version int
}

// transcript is the rendered chat. Its slices are shared with the cache:
// callers must not modify them.
type transcript struct {
	key    transcriptKey
	ok     bool
	lines  []string
	starts []int // first line of each message
	places []placement
}

// resetMessages drops the open chat's messages and everything rendered from them.
func (m *model) resetMessages() {
	m.messages, m.msgCache = nil, nil
	m.tr = transcript{}
	m.version++
}

// setMessages replaces the open chat's messages, keeping the rendering of
// those that did not change: a refetch that brought nothing new costs a
// comparison, a new message costs rendering that one message.
func (m *model) setMessages(next []ipc.Message) {
	if len(next) == len(m.messages) {
		same := true
		for i := range next {
			// An image that could not be read may be readable now: not "same".
			unreadable := next[i].ImagePath != "" && m.images[next[i].ImagePath] == nil
			if unreadable || !reflect.DeepEqual(m.messages[i], next[i]) {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	old := make(map[string]*ipc.Message, len(m.messages))
	for i := range m.messages {
		old[m.messages[i].ID] = &m.messages[i]
	}
	live := make(map[string]struct{}, len(next))
	for i := range next {
		n := &next[i]
		live[n.ID] = struct{}{}
		// An image that could not be read may be readable now.
		retry := n.ImagePath != "" && m.images[n.ImagePath] == nil
		if retry {
			delete(m.images, n.ImagePath)
		}
		if o := old[n.ID]; retry || o != nil && !reflect.DeepEqual(*o, *n) {
			delete(m.msgCache, n.ID)
		}
	}
	for id := range m.msgCache {
		if _, ok := live[id]; !ok {
			delete(m.msgCache, id)
		}
	}
	m.messages = next
	m.version++
}

// cachedMsg renders a message, or returns the rendering from last time if
// nothing that affects it changed. Messages without an ID can't be told
// apart and are never cached.
func (m *model) cachedMsg(msg *ipc.Message, rk renderKey, group bool) ([]string, *placement) {
	if msg.ID == "" {
		return m.formatMsg(*msg, rk.w)
	}
	k := msgKey{rk, msg.ID == m.selID, group}
	if r, ok := m.msgCache[msg.ID]; ok && r.key == k {
		return r.lines, r.place
	}
	lines, place := m.formatMsg(*msg, rk.w)
	if m.msgCache == nil {
		m.msgCache = map[string]renderedMsg{}
	}
	m.msgCache[msg.ID] = renderedMsg{k, lines, place}
	return lines, place
}

// messageLines renders all messages of the selected chat. starts[i] is the
// first line of message i. The result is read-only and cached until the
// messages, the selection, or the size change.
func (m *model) messageLines(w int) (lines []string, starts []int, places []placement) {
	rk := renderKey{w, m.dims().rows, m.showEdits, m.support}
	tk := transcriptKey{rk, m.selID, m.version}
	if m.tr.ok && m.tr.key == tk {
		return m.tr.lines, m.tr.starts, m.tr.places
	}
	group := false
	if c, ok := m.selectedChat(); ok {
		group = c.IsGroup
	}
	lastDate := ""
	for i := range m.messages {
		msg := &m.messages[i]
		if msg.Date != lastDate { // date separator whenever the day changes
			lastDate = msg.Date
			label := " " + msg.Date + " "
			side := sDivider.Render(strings.Repeat("─", max((w-width(label))/2-1, 0)))
			lines = append(lines, side+" "+
				lipgloss.NewStyle().Foreground(cMuted).Background(cDateBg).Bold(true).Render(label)+" "+side, "")
		}
		starts = append(starts, len(lines))
		ml, p := m.cachedMsg(msg, rk, group)
		if p != nil {
			abs := *p // the cache keeps the message-relative position
			abs.line += len(lines)
			places = append(places, abs)
		}
		lines = append(lines, ml...)
		lines = append(lines, "")
	}
	m.tr = transcript{key: tk, ok: true, lines: lines, starts: starts, places: places}
	return lines, starts, places
}

func (m *model) formatMsg(msg ipc.Message, w int) ([]string, *placement) {
	textW := max(w-6, 1)
	group := false
	if c, ok := m.selectedChat(); ok {
		group = c.IsGroup
	}

	// Meta line: sender (only in groups: in a 1:1 chat the title says who), time, tags.
	var meta strings.Builder
	if msg.ID == m.selID {
		meta.WriteString(sTitle.Render("▶ "))
	}
	if msg.FromMe {
		meta.WriteString(sMuted.Render("You  "))
	} else if group {
		meta.WriteString(senderStyle(msg.Sender).Render(msg.Sender) + "  ")
	}
	meta.WriteString(sMuted.Render(msg.Time))
	if len(msg.Edits) > 0 {
		meta.WriteString(sMuted.Render(" · edited"))
		if !m.showEdits {
			meta.WriteString(sMuted.Render(fmt.Sprintf(" (%d, h to show)", len(msg.Edits))))
		}
	}
	if msg.Deleted {
		meta.WriteString(lipgloss.NewStyle().Foreground(cDeleted).Bold(true).Render(" · deleted"))
	}
	lines := []string{meta.String()}

	if msg.Quote != "" {
		lines = append(lines, sHint.Render("▎ "+trunc(msg.Quote, max(textW-2, 1))))
	}
	if m.showEdits && len(msg.Edits) > 0 { // earlier versions, oldest first
		for _, v := range msg.Edits {
			lines = append(lines, sHint.Render("✎ "+v.Time))
			for _, l := range block(v.Content, textW) {
				lines = append(lines, sMuted.Strikethrough(true).Render(" "+l+" "))
			}
		}
		lines = append(lines, sHint.Render("✎ current"))
	}

	// The image sits above its caption and is aligned like the rest of the bubble.
	var place *placement
	if msg.ImagePath != "" {
		if img := m.image(msg.ImagePath); img != nil {
			cols, rows := m.imageCells(img, textW, m.dims().rows*2/3)
			place = &placement{line: len(lines), cols: cols, rows: rows, path: msg.ImagePath, img: img}
			for r := range rows {
				label := ""
				if r == 0 {
					label = trunc("🖼 image", cols)
				}
				lines = append(lines, sHint.Render(pad(label, cols)))
			}
		}
	}

	bg, content := cTheirBg, msg.Content
	if msg.FromMe {
		bg = cMyBg
	}
	bubble := lipgloss.NewStyle().Foreground(cText).Background(bg)
	if msg.Deleted {
		bubble = bubble.Foreground(cDeleted)
		if msg.Placeholder {
			bubble, content = bubble.Italic(true), "⊘ This message was deleted"
		}
	}
	if content != "" {
		for _, l := range block(content, textW) {
			lines = append(lines, bubble.Render(" "+l+" "))
		}
	}
	if msg.Reactions != "" {
		lines = append(lines, sMuted.Render(msg.Reactions))
	}

	if msg.FromMe { // right-align own messages
		for i, l := range lines {
			lines[i] = strings.Repeat(" ", max(w-width(l)-1, 0)) + l
		}
		if place != nil {
			place.col = width(lines[place.line]) - place.cols
		}
	}
	return lines, place
}

// imageCells is the size in cells to show an image at: as wide as allowed, but
// at most maxRows and 3/8 of the width high, keeping the aspect ratio.
func (m *model) imageCells(img image.Image, maxCols, maxRows int) (cols, rows int) {
	maxCols = max(maxCols, 1)
	maxRows = max(min(maxRows, maxCols*3/8), 1)
	cols, rows = m.support.ImageSize(img, maxCols, 0)
	if rows > maxRows {
		cols, rows = m.support.ImageSize(img, 0, maxRows)
	}
	return max(min(cols, maxCols), 1), max(rows, 1)
}

// block word-wraps text and pads all lines to the longest, so a message
// renders as a solid bubble instead of ragged strips.
func block(text string, w int) []string {
	text = strings.NewReplacer("\r", "", "\t", " ").Replace(text)
	lines := strings.Split(ansi.Wrap(text, w, ""), "\n")
	longest := 0
	for _, l := range lines {
		longest = max(longest, width(l))
	}
	for i, l := range lines {
		lines[i] = l + strings.Repeat(" ", longest-width(l))
	}
	return lines
}

// ── Input and status bars ─────────────────────────────────────────────────

// inputLine renders the input row for w columns, and the cursor's column in it.
func (m *model) inputLine(w int) (string, int) {
	prefix := ""
	if t := m.target; t != nil {
		label := "↩ "
		switch {
		case m.editing:
			label = "✎ Edit "
		case m.reacting:
			label = "React to "
		}
		prefix = sHint.Render(label + trunc(quoteLine(*t), max(m.w/4, 10)) + " ")
	}
	prefix += sTitle.Render("❯ ")
	avail := max(w-width(prefix)-1, 1)

	switch {
	case m.focus == focusInput:
		// Scroll the visible window so the cursor is always visible.
		start := 0
		for start < m.cursor && width(string(m.input[start:m.cursor])) >= avail {
			start++
		}
		text := ansi.Truncate(string(m.input[start:]), avail, "")
		return prefix + text, width(prefix) + width(string(m.input[start:m.cursor]))
	case len(m.input) == 0:
		return prefix + sHint.Render(trunc("Type a message, or /file <path> to send a file…", avail)), 0
	}
	return prefix + trunc(string(m.input), avail), 0
}

func hints(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, sText.Bold(true).Render(pairs[i])+sMuted.Render(" "+pairs[i+1]))
	}
	return strings.Join(parts, sDivider.Render(" · "))
}

func (m *model) statusLine() string {
	var s string
	switch {
	case m.syncDone():
		s = sAccent.Render(" ✓ synced")
	case m.syncCount > 0:
		s = sMuted.Render(fmt.Sprintf(" syncing… %d", m.syncCount))
	default:
		s = sMuted.Render(" syncing…")
	}
	if time.Since(m.statusAt) < 4*time.Second {
		s += sText.Render("  " + m.status)
	}
	s += "   "
	switch m.focus {
	case focusMessages:
		s += hints("j/k", "select", "r", "reply", "+", "react", "e", "edit", "h", "history", "g/G", "top/end", "Esc", "back")
	case focusSearch:
		s += hints("type", "filter", "↑/↓", "select", "Enter", "open", "Tab", "keep", "Esc", "clear")
	default:
		if len(m.providers) > 1 {
			s += hints("j/k", "move", "/", "search", "f", "service", "i", "type", "q", "quit")
		} else {
			s += hints("j/k", "move", "/", "search", "g/G", "top/end", "i", "type", "q", "quit")
		}
	}
	return pad(s, m.w)
}

// screenImages are the images the current screen shows: the chat's pictures
// inside the message pane, none on the QR and too-small screens.
func (m *model) screenImages() []tea.Image {
	if m.w < minWidth || m.h < minHeight || m.hasQR() {
		return nil
	}
	d := m.dims()
	_, images := m.messagePane(d.msgInner, d.rows)
	return images
}

// serviceStatus says what is wrong with a service that is not online; named
// puts its name in front, for headers that show several.
func serviceStatus(p ipc.ProviderInfo, named bool) string {
	s := "offline"
	switch {
	case p.LoggedOut:
		s = "logged out: restart to link again"
	case p.Error != "":
		s = "failed: " + trunc(firstLine(p.Error), 60)
	}
	if named {
		return p.Name + ": " + s
	}
	return s
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

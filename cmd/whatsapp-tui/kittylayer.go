package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/image/draw"
)

// kittyLayer draws images with plain Kitty graphics placements, by writing
// escape sequences next to Bubble Tea's own output.
//
// Bubble Tea's Kitty support draws with Unicode placeholders. Terminals that
// only render ordinary placements, like termica, show nothing for those. A
// plain placement is put at a cell, over the text, and stays where it is until
// deleted, so the layer re-places whatever changed after every update.
type kittyLayer struct {
	sent map[string]sentImage // transmitted pictures by key

	// A full repaint (the first frame, a resize) clears the screen, which also
	// deletes pictures and placements for good. Bubble Tea repaints a moment
	// after the window size changes, so nothing is placed until settle has
	// passed, and everything is sent again then.
	settle    time.Duration
	holdUntil time.Time
	nextID    uint32
	shown     []placement2 // what is on screen now
}

// sentImage is a picture the terminal holds, and its size as transmitted.
type sentImage struct {
	id   uint32
	w, h int
}

// placement2 is one image on screen: the terminal cells it covers and which
// part of the picture, in pixels of the transmitted picture, fills them.
type placement2 struct {
	id         uint32
	col, row   int
	cols, rows int
	srcX, srcY int
	srcW, srcH int
}

const (
	maxSentImages = 48   // beyond this the terminal's copies are dropped and sent again when needed
	maxSentPixels = 1280 // long side of a transmitted picture: larger ones are scaled down
	apcChunk      = 4096 // base64 bytes per transmission chunk
	esc           = "\x1b"
	st            = esc + `\`
)

func apc(params, payload string) string {
	if payload == "" {
		return esc + "_G" + params + st
	}
	return esc + "_G" + params + ";" + payload + st
}

// resized is called when the window size changes: the terminal drops the
// images, so forget them and wait for the repaint to be over. It returns how
// long to wait.
func (l *kittyLayer) resized() time.Duration {
	l.sent, l.shown = nil, nil
	l.holdUntil = time.Now().Add(l.settle)
	return l.settle
}

// clear removes every picture and placement, and forgets what was sent.
func (l *kittyLayer) clear() string {
	l.sent, l.shown = nil, nil
	return apc("a=d,d=A,q=2", "")
}

// sync returns the sequence that makes the screen show images, or "" if it
// already does. Each image is clipped to its Clip rectangle.
func (l *kittyLayer) sync(images []tea.Image) string {
	if time.Now().Before(l.holdUntil) {
		return ""
	}
	var transmit strings.Builder
	var want []placement2
	for _, im := range images {
		if im.Image == nil {
			continue
		}
		box := image.Rect(im.X, im.Y, im.X+im.Width, im.Y+im.Height)
		if im.Clip != nil {
			box = box.Intersect(*im.Clip)
		}
		if box.Empty() || im.Width <= 0 || im.Height <= 0 {
			continue
		}
		si, ok := l.sent[im.Key]
		if !ok {
			if len(l.sent) >= maxSentImages {
				transmit.WriteString(apc("a=d,d=A,q=2", ""))
				l.sent = nil
			}
			var data string
			si, data = l.encode(im.Image)
			if l.sent == nil {
				l.sent = map[string]sentImage{}
			}
			l.sent[im.Key] = si
			transmit.WriteString(data)
		}
		// The part of the picture that is inside the clip, scaled the same
		// way as the cells.
		left, top := box.Min.X-im.X, box.Min.Y-im.Y
		want = append(want, placement2{
			id: si.id, col: box.Min.X, row: box.Min.Y, cols: box.Dx(), rows: box.Dy(),
			srcX: left * si.w / im.Width, srcY: top * si.h / im.Height,
			srcW: max(box.Dx()*si.w/im.Width, 1), srcH: max(box.Dy()*si.h/im.Height, 1),
		})
	}
	if slices.Equal(want, l.shown) {
		return transmit.String()
	}
	l.shown = want

	var b strings.Builder
	b.WriteString(transmit.String())
	b.WriteString(apc("a=d,d=a,q=2", "")) // all placements; the pictures stay for next time
	if len(want) > 0 {
		b.WriteString(esc + "7") // save the cursor: Bubble Tea owns it
		for i, p := range want {
			fmt.Fprintf(&b, "%s[%d;%dH", esc, p.row+1, p.col+1)
			b.WriteString(apc(fmt.Sprintf("a=p,i=%d,p=%d,x=%d,y=%d,w=%d,h=%d,c=%d,r=%d,C=1,z=1,q=2",
				p.id, i+1, p.srcX, p.srcY, p.srcW, p.srcH, p.cols, p.rows), ""))
		}
		b.WriteString(esc + "8")
	}
	return b.String()
}

// encode makes the transmission of img: a PNG, scaled down if large, in chunks.
func (l *kittyLayer) encode(img image.Image) (sentImage, string) {
	b := img.Bounds()
	if long := max(b.Dx(), b.Dy()); long > maxSentPixels {
		w, h := b.Dx()*maxSentPixels/long, b.Dy()*maxSentPixels/long
		small := image.NewNRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
		draw.ApproxBiLinear.Scale(small, small.Bounds(), img, b, draw.Src, nil)
		img, b = small, small.Bounds()
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return sentImage{}, ""
	}
	l.nextID++
	si := sentImage{id: l.nextID, w: b.Dx(), h: b.Dy()}
	data := base64.StdEncoding.EncodeToString(buf.Bytes())

	var out strings.Builder
	for first := true; len(data) > 0; first = false {
		n := min(apcChunk, len(data))
		chunk := data[:n]
		data = data[n:]
		more := 0
		if len(data) > 0 {
			more = 1
		}
		params := fmt.Sprintf("m=%d", more)
		if first {
			params = fmt.Sprintf("a=t,i=%d,f=100,q=2,%s", si.id, params)
		}
		out.WriteString(apc(params, chunk))
	}
	return si, out.String()
}

package main

import (
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// chatPanel shows one server's text chat with an input box. The same chat
// can be shown in several tabs (each panel keeps its own position).
type chatPanel struct {
	root    fyne.CanvasObject
	box     *fyne.Container
	scroll  *container.Scroll
	entry   *widget.Entry
	send    *widget.Button
	lastSeq int64
	key     string // whose chat is shown; a new key starts over
}

func newChatPanel(title, placeholder string, onSend func(string)) *chatPanel {
	p := &chatPanel{box: container.NewVBox()}
	p.scroll = container.NewVScroll(p.box)
	p.entry = widget.NewEntry()
	p.entry.SetPlaceHolder(placeholder)
	do := func() {
		t := p.entry.Text
		if t == "" {
			return
		}
		p.entry.SetText("")
		onSend(t)
	}
	p.entry.OnSubmitted = func(string) { do() }
	p.send = widget.NewButtonWithIcon("", theme.MailSendIcon(), do)
	p.root = container.NewBorder(bold(title), container.NewBorder(nil, nil, nil, p.send, p.entry), nil, nil, p.scroll)
	return p
}

func (p *chatPanel) setEnabled(on bool) {
	if on {
		p.entry.Enable()
		p.send.Enable()
	} else {
		p.entry.Disable()
		p.send.Disable()
	}
}

// show displays a whole chat; with a new key the old lines are dropped first.
func (p *chatPanel) show(key string, lines []chatLine) {
	if key != p.key {
		p.key = key
		p.box.Objects = nil
		p.lastSeq = 0
		p.box.Refresh()
	}
	for _, l := range lines {
		p.add(l)
	}
}

func (p *chatPanel) add(l chatLine) {
	if l.Seq != 0 && l.Seq <= p.lastSeq {
		return
	}
	if l.Seq != 0 {
		p.lastSeq = l.Seq
	}
	ts := time.Unix(l.TS, 0).Format("15:04")
	var rt *widget.RichText
	if l.System {
		rt = widget.NewRichText(&widget.TextSegment{Text: ts + "  " + l.Text,
			Style: widget.RichTextStyle{ColorName: theme.ColorNamePlaceHolder, TextStyle: fyne.TextStyle{Italic: true}}})
	} else {
		nameColor := theme.ColorNamePrimary
		if l.From == selfID {
			nameColor = theme.ColorNameSuccess
		}
		rt = widget.NewRichText(
			&widget.TextSegment{Text: l.Name, Style: widget.RichTextStyle{Inline: true, ColorName: nameColor, TextStyle: fyne.TextStyle{Bold: true}}},
			&widget.TextSegment{Text: "  " + ts, Style: widget.RichTextStyle{Inline: true, ColorName: theme.ColorNamePlaceHolder, SizeName: theme.SizeNameCaptionText}},
			&widget.TextSegment{Text: l.Text, Style: widget.RichTextStyleParagraph},
		)
	}
	rt.Wrapping = fyne.TextWrapWord
	p.box.Add(rt)
	if n := len(p.box.Objects); n > 200 {
		p.box.Objects = p.box.Objects[n-200:]
	}
	p.box.Refresh()
	p.scroll.ScrollToBottom()
}

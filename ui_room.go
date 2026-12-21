package main

import (
	"fmt"
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// roomUI is the voice tab: the voice room I'm in (mine, or the one of the
// server I'm connected to) with people, text chat and mic controls.
type roomUI struct {
	u    *ui
	root fyne.CanvasObject
	v    voiceView

	lobby               *fyne.Container
	myText, thereText   *widget.Label
	myBtn, thereBtn     *widget.Button
	rooms               *fyne.Container
	inside              *fyne.Container
	title, sub          *widget.Label
	inviteBtn, leaveBtn *widget.Button

	chatBox    *fyne.Container
	chatScroll *container.Scroll
	chatEntry  *widget.Entry
	lastSeq    int64
	roomKey    string

	members    []roomMember
	memberList *widget.List
	speaking   map[uint64]bool

	micBtn, deafBtn *widget.Button
	meter           *levelMeter
	voiceInfo       *widget.Label
	voiceWarn       *widget.Label
	mutedByDeaf     bool
}

type memberRow struct {
	dot       *canvas.Circle
	name, sub *widget.Label
	vol, more *widget.Button
}

var (
	colSpeaking = color.NRGBA{0x3b, 0xa5, 0x5d, 0xff}
	colIdle     = color.NRGBA{0x80, 0x80, 0x80, 0x60}
)

func newRoomUI(u *ui) *roomUI {
	r := &roomUI{u: u, speaking: map[uint64]bool{}}

	// ---- header ----
	r.title = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	r.title.SizeName = theme.SizeNameSubHeadingText
	r.title.Truncation = fyne.TextTruncateEllipsis
	r.sub = widget.NewLabel("")
	r.sub.Truncation = fyne.TextTruncateEllipsis
	r.inviteBtn = widget.NewButtonWithIcon("Davet et", theme.MailSendIcon(), func() { u.inviteDialog(inviteVoice) })
	r.leaveBtn = widget.NewButtonWithIcon("Ayrıl", theme.LogoutIcon(), r.leave)
	r.leaveBtn.Importance = widget.DangerImportance
	header := container.NewBorder(nil, nil, nil, container.NewHBox(r.inviteBtn, r.leaveBtn), container.NewVBox(r.title, r.sub))

	// ---- chat ----
	r.chatBox = container.NewVBox()
	r.chatScroll = container.NewVScroll(r.chatBox)
	r.chatEntry = widget.NewEntry()
	r.chatEntry.SetPlaceHolder("Mesaj yaz ve Enter'a bas")
	send := func() {
		t := r.chatEntry.Text
		r.chatEntry.SetText("")
		sendChat(t)
	}
	r.chatEntry.OnSubmitted = func(string) { send() }
	sendBtn := widget.NewButtonWithIcon("", theme.MailSendIcon(), send)
	chat := container.NewBorder(bold("Sohbet"), container.NewBorder(nil, nil, nil, sendBtn, r.chatEntry), nil, nil, r.chatScroll)

	// ---- people in the room ----
	rows := map[fyne.CanvasObject]*memberRow{}
	r.memberList = widget.NewList(
		func() int { return len(r.members) },
		func() fyne.CanvasObject {
			m := &memberRow{dot: canvas.NewCircle(colIdle), name: bold(""), sub: widget.NewLabel(""),
				vol:  widget.NewButtonWithIcon("", theme.VolumeUpIcon(), nil),
				more: widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), nil)}
			m.name.Truncation = fyne.TextTruncateEllipsis
			m.sub.Truncation = fyne.TextTruncateEllipsis
			m.sub.SizeName = theme.SizeNameCaptionText
			m.vol.Importance = widget.LowImportance
			m.more.Importance = widget.LowImportance
			dot := container.NewCenter(container.NewGridWrap(fyne.NewSize(12, 12), m.dot))
			o := container.NewBorder(nil, nil, dot, container.NewHBox(m.vol, m.more), container.NewVBox(m.name, m.sub))
			rows[o] = m
			return o
		},
		func(i widget.ListItemID, o fyne.CanvasObject) {
			m := rows[o]
			if m == nil || i >= len(r.members) {
				return
			}
			x := r.members[i]
			name := x.Name
			if x.ID == selfID {
				name += " (sen)"
			}
			m.name.SetText(name)
			sub := ""
			if x.Host {
				sub = "Oda sahibi"
			}
			if x.Muted {
				if sub != "" {
					sub += "  •  "
				}
				sub += "mikrofonu kapalı"
			} else if v := voiceVolume(x.ID); x.ID != selfID && v != 1 {
				if sub != "" {
					sub += "  •  "
				}
				sub += fmt.Sprintf("ses %%%d", int(v*100+0.5))
			}
			m.sub.SetText(sub)
			c := colIdle
			if r.speaking[x.ID] && !x.Muted {
				c = colSpeaking
			}
			if m.dot.FillColor != c {
				m.dot.FillColor = c
				m.dot.Refresh()
			}
			if x.ID == selfID {
				m.vol.Hide()
				m.more.Hide()
				return
			}
			m.vol.Show()
			m.more.Show()
			id, nm, btn := x.ID, x.Name, m.more
			m.vol.OnTapped = func() { u.volumeDialog(id, nm) }
			m.more.OnTapped = func() { u.personMenu(id, nm, r.v.At == voiceMine, btn) }
		},
	)
	r.memberList.OnSelected = func(widget.ListItemID) { r.memberList.UnselectAll() }
	people := container.NewBorder(bold("Odadakiler"), nil, nil, nil, r.memberList)
	body := container.NewHSplit(chat, people)
	body.Offset = 0.64

	// ---- voice bar ----
	r.micBtn = widget.NewButtonWithIcon("Mikrofonu kapat", theme.MediaRecordIcon(), func() {
		r.mutedByDeaf = false
		voiceSetMuted(!vcMuted())
		r.updateVoice()
	})
	r.deafBtn = widget.NewButtonWithIcon("Sesi kapat", theme.VolumeMuteIcon(), r.toggleDeaf)
	settings := widget.NewButtonWithIcon("Ses ayarları", theme.SettingsIcon(), u.showVoiceSettings)
	settings.Importance = widget.LowImportance
	r.meter = newLevelMeter()
	r.voiceInfo = hint("")
	r.voiceWarn = widget.NewLabel("")
	r.voiceWarn.Wrapping = fyne.TextWrapWord
	r.voiceWarn.Importance = widget.WarningImportance
	r.voiceWarn.Hide()
	voiceBar := container.NewVBox(
		widget.NewSeparator(),
		container.NewBorder(nil, nil, container.NewHBox(r.micBtn, r.deafBtn), settings,
			container.NewBorder(nil, nil, widget.NewLabel("Mikrofon:"), nil, vcenter(r.meter))),
		r.voiceInfo,
		r.voiceWarn,
	)
	r.inside = container.NewBorder(container.NewVBox(header, widget.NewSeparator()), voiceBar, nil, nil, body)
	r.inside.Hide()

	// ---- lobby ----
	r.myText = widget.NewLabel("")
	r.myText.Wrapping = fyne.TextWrapWord
	r.myBtn = widget.NewButtonWithIcon("Sesli odamı aç", theme.VolumeUpIcon(), u.openMyVoice)
	r.myBtn.Importance = widget.HighImportance
	r.myBtn.Disable()
	r.thereText = widget.NewLabel("")
	r.thereText.Wrapping = fyne.TextWrapWord
	r.thereBtn = widget.NewButtonWithIcon("Katıl", theme.LoginIcon(), nil)
	r.thereBtn.Importance = widget.HighImportance
	r.rooms = container.NewVBox()
	testBtn := widget.NewButtonWithIcon("Mikrofonu ve hoparlörü test et", theme.SettingsIcon(), u.showVoiceSettings)
	r.lobby = container.NewVBox(
		bold("Kendi sesli odan"),
		container.NewBorder(nil, nil, nil, r.myBtn, r.myText),
		widget.NewSeparator(),
		bold("Bağlı olduğun sunucu"),
		container.NewBorder(nil, nil, nil, r.thereBtn, r.thereText),
		r.rooms,
		widget.NewSeparator(),
		container.NewHBox(testBtn),
	)
	r.root = container.NewStack(container.NewVScroll(r.lobby), r.inside)
	r.update(voiceView{})
	return r
}

func (r *roomUI) steamReady() { r.myBtn.Enable() }

// friendsChanged lists friends with an open voice room (for the lobby).
func (r *roomUI) friendsChanged(all []friend) {
	r.rooms.Objects = nil
	if r.u.client.v.State == sessNone {
		for _, f := range all {
			if !f.roomOpen {
				continue
			}
			id := f.id
			b := widget.NewButtonWithIcon("Bağlan ve katıl", theme.LoginIcon(), func() { r.u.joinVoice(id) })
			text := f.name + " — sesli odası açık"
			if f.roomCount > 0 {
				text += fmt.Sprintf(" (%d kişi)", f.roomCount)
			}
			l := widget.NewLabel(text)
			l.Truncation = fyne.TextTruncateEllipsis
			r.rooms.Add(container.NewBorder(nil, nil, nil, b, l))
		}
	}
	r.rooms.Refresh()
}

// update redraws from the voice state.
func (r *roomUI) update(v voiceView) {
	r.v = v
	sess := r.u.client.v
	if v.MyOpen {
		r.myText.SetText("Sesli odan açık.")
		r.myBtn.Hide()
	} else {
		r.myText.SetText("Kapalı. Açarsan sunucuna bağlı arkadaşların katılabilir.")
		r.myBtn.Show()
	}
	switch {
	case sess.State == sessMember && sess.HostVoice:
		r.thereText.SetText(sess.HostName + " adlı arkadaşının sesli sohbet odası açık.")
		r.thereBtn.OnTapped = func() { r.u.joinVoice(sess.Host) }
		r.thereBtn.Show()
	case sess.State == sessMember:
		r.thereText.SetText(sess.HostName + " adlı arkadaşının sesli sohbet odası açık değil. Açtığında burada \"Katıl\" çıkar.")
		r.thereBtn.Hide()
	case sess.State == sessJoining:
		r.thereText.SetText(sess.HostName + " adlı arkadaşının sunucusuna bağlanılıyor...")
		r.thereBtn.Hide()
	case sess.State == sessLegacy:
		r.thereText.SetText(sess.HostName + " eski sürüm kullanıyor; sesli sohbet yok.")
		r.thereBtn.Hide()
	default:
		r.thereText.SetText("Bir arkadaşının sesli odasına katılmak için \"Arkadaşa bağlan\" sekmesinden sunucusuna bağlan.")
		r.thereBtn.Hide()
	}

	tab := "Sesli sohbet"
	if v.At == voiceNowhere {
		r.inside.Hide()
		r.lobby.Show()
		r.roomKey = ""
	} else {
		tab = "Sesli sohbet (odadasın)"
		key := fmt.Sprint(v.At, v.HostID)
		if key != r.roomKey { // just entered: show the whole chat
			r.roomKey = key
			r.chatBox.Objects = nil
			r.lastSeq = 0
		}
		for _, l := range v.Chat {
			r.addChat(l)
		}
		r.members = v.Members
		r.memberList.Refresh()
		if v.At == voiceMine {
			r.title.SetText("Senin sesli odan")
			r.leaveBtn.SetText("Odayı kapat")
		} else {
			r.title.SetText(v.HostName + " adlı arkadaşının sesli odası")
			r.leaveBtn.SetText("Ayrıl")
		}
		r.sub.SetText(fmt.Sprintf("%d kişi", len(v.Members)))
		r.lobby.Hide()
		r.inside.Show()
	}
	if r.u.roomTb != nil && r.u.roomTb.Text != tab {
		r.u.roomTb.Text = tab
		r.u.tabs.Refresh()
	}
	r.updateVoice()
}

func (r *roomUI) addChat(l chatLine) {
	if l.Seq != 0 && l.Seq <= r.lastSeq {
		return
	}
	if l.Seq != 0 {
		r.lastSeq = l.Seq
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
	r.chatBox.Add(rt)
	if n := len(r.chatBox.Objects); n > 200 {
		r.chatBox.Objects = r.chatBox.Objects[n-200:]
	}
	r.chatBox.Refresh()
	r.chatScroll.ScrollToBottom()
}

func (r *roomUI) leave() {
	if r.v.At == voiceMine {
		r.u.closeMyVoice()
		return
	}
	exitVoice()
}

// toggleDeaf: like Discord, turning the sound off also closes the mic.
func (r *roomUI) toggleDeaf() {
	if vcDeaf() {
		voiceSetDeaf(false)
		if r.mutedByDeaf {
			voiceSetMuted(false)
		}
		r.mutedByDeaf = false
	} else {
		voiceSetDeaf(true)
		if !vcMuted() {
			voiceSetMuted(true)
			r.mutedByDeaf = true
		}
	}
	r.updateVoice()
}

func (r *roomUI) updateVoice() {
	if vcMuted() {
		r.micBtn.SetText("Mikrofonu aç")
		r.micBtn.Importance = widget.WarningImportance
	} else {
		r.micBtn.SetText("Mikrofonu kapat")
		r.micBtn.Importance = widget.MediumImportance
	}
	r.micBtn.Refresh()
	if vcDeaf() {
		r.deafBtn.SetText("Sesi aç")
		r.deafBtn.Importance = widget.WarningImportance
	} else {
		r.deafBtn.SetText("Sesi kapat")
		r.deafBtn.Importance = widget.MediumImportance
	}
	r.deafBtn.Refresh()
	vc.Lock()
	ptt, vk, in := vc.ptt, vc.pttVK, vc.cfg.InDev
	vc.Unlock()
	mic := "Steam mikrofonu"
	if in != "" {
		mic = in
	}
	switch {
	case !voiceActive() && r.v.At != voiceNowhere:
		r.voiceInfo.SetText("Ses açılamadı. Ses ayarlarından cihazlarını kontrol et.")
	case ptt:
		r.voiceInfo.SetText("Bas-konuş: konuşmak için \"" + pttLabel(vk) + "\" basılı tut  •  " + mic)
	default:
		r.voiceInfo.SetText("Konuştuğunda sesin otomatik iletilir  •  " + mic)
	}
	if p := voiceProblem(); p != "" {
		r.voiceWarn.SetText(p)
		r.voiceWarn.Show()
	} else {
		r.voiceWarn.Hide()
	}
}

func pttLabel(vk int) string {
	for _, k := range pttKeys {
		if k.VK == vk {
			return k.Label
		}
	}
	return fmt.Sprintf("tuş %d", vk)
}

// meterValue maps a level in dBFS to 0..1 for a progress bar.
func meterValue(db float64) float64 {
	v := (db + 60) / 60
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}

// tick refreshes speaking dots and the mic meter (5 times a second).
func (r *roomUI) tick() {
	if r.v.At == voiceNowhere || !voiceActive() {
		if len(r.speaking) > 0 {
			r.speaking = map[uint64]bool{}
			r.memberList.Refresh()
		}
		return
	}
	lvl, sending := micLevel()
	r.meter.set(meterValue(lvl), sending)
	now := speakingNow()
	changed := len(now) != len(r.speaking)
	for id := range now {
		if !r.speaking[id] {
			changed = true
		}
	}
	r.speaking = now
	if changed {
		r.memberList.Refresh()
	}
	if p := voiceProblem(); p != r.voiceWarn.Text {
		r.updateVoice()
	}
}

// levelMeter is a plain horizontal level bar (green while sent, grey otherwise).
type levelMeter struct {
	widget.BaseWidget
	bg, fill *canvas.Rectangle
	value    float64
}

func newLevelMeter() *levelMeter {
	m := &levelMeter{bg: canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground)), fill: canvas.NewRectangle(colIdle)}
	m.bg.CornerRadius, m.fill.CornerRadius = 4, 4
	m.ExtendBaseWidget(m)
	return m
}

func (m *levelMeter) set(v float64, active bool) {
	c := color.Color(colIdle)
	if active {
		c = colSpeaking
	}
	if v == m.value && m.fill.FillColor == c {
		return
	}
	m.value, m.fill.FillColor = v, c
	m.Refresh()
}

func (m *levelMeter) CreateRenderer() fyne.WidgetRenderer { return &meterRenderer{m} }

type meterRenderer struct{ m *levelMeter }

func (r *meterRenderer) Layout(s fyne.Size) {
	r.m.bg.Resize(s)
	r.m.fill.Resize(fyne.NewSize(s.Width*float32(r.m.value), s.Height))
}
func (r *meterRenderer) MinSize() fyne.Size { return fyne.NewSize(120, 14) }
func (r *meterRenderer) Refresh() {
	r.Layout(r.m.Size())
	r.m.fill.Refresh()
}
func (r *meterRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.m.bg, r.m.fill} }
func (r *meterRenderer) Destroy()                     {}

// vcenter centres an object vertically while letting it fill the width.
func vcenter(o fyne.CanvasObject) fyne.CanvasObject {
	return container.NewVBox(layout.NewSpacer(), o, layout.NewSpacer())
}

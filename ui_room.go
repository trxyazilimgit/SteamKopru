package main

import (
	"fmt"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// roomUI is the "Sunucu sohbeti" tab: the always-on text chat of a server
// (mine, or the friend's I'm connected to), who is there, and the voice
// chat that can be switched on and off right here.
type roomUI struct {
	u *ui

	root fyne.CanvasObject
	sel  int // chatMine / chatThere
	v    voiceView
	sess sessionView

	picker              *widget.RadioGroup
	title, status       *widget.Label
	voiceBtn, inviteBtn *widget.Button
	chat                *chatPanel

	members    []roomMember
	memberList *widget.List
	speaking   map[uint64]bool

	voiceBar        *fyne.Container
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
	colInVoice  = color.NRGBA{0x3b, 0xa5, 0x5d, 0x70}
)

const (
	pickMine  = "Benim sunucum"
	pickThere = "Bağlı olduğum sunucu"
)

func newRoomUI(u *ui) *roomUI {
	r := &roomUI{u: u, speaking: map[uint64]bool{}}

	// ---- which server ----
	r.picker = widget.NewRadioGroup([]string{pickMine, pickThere}, nil)
	r.picker.Horizontal = true
	r.picker.Required = true
	r.picker.Selected = pickMine
	r.picker.Hide()

	// ---- header: title, state, voice on/off ----
	r.title = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	r.title.SizeName = theme.SizeNameSubHeadingText
	r.title.Truncation = fyne.TextTruncateEllipsis
	r.status = widget.NewLabel("")
	r.status.Truncation = fyne.TextTruncateEllipsis
	r.voiceBtn = widget.NewButtonWithIcon("", theme.VolumeUpIcon(), nil)
	r.inviteBtn = widget.NewButtonWithIcon("Davet et", theme.MailSendIcon(), func() { u.inviteDialog(inviteGame) })
	r.inviteBtn.Importance = widget.LowImportance
	header := container.NewBorder(nil, nil, nil, container.NewHBox(r.inviteBtn, r.voiceBtn),
		container.NewVBox(r.title, r.status))

	// ---- chat ----
	r.chat = newChatPanel("Sohbet", "Mesaj yaz ve Enter'a bas", func(t string) { sendChat(r.sel, t) })

	// ---- people ----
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
				sub = "Sunucu sahibi  •  "
			}
			switch {
			case x.Voice && x.Muted:
				sub += "seste, mikrofonu kapalı"
			case x.Voice:
				sub += "seste"
			default:
				sub += "sohbette"
			}
			if v := voiceVolume(x.ID); x.ID != selfID && v != 1 {
				sub += fmt.Sprintf("  •  ses %%%d", int(v*100+0.5))
			}
			m.sub.SetText(sub)
			c := colIdle
			switch {
			case r.speaking[x.ID] && x.Voice && !x.Muted:
				c = colSpeaking
			case x.Voice:
				c = colInVoice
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
			m.more.OnTapped = func() { u.personMenu(id, nm, r.sel == chatMine, btn) }
		},
	)
	r.memberList.OnSelected = func(widget.ListItemID) { r.memberList.UnselectAll() }
	people := container.NewBorder(bold("Sunucudakiler"), nil, nil, nil, r.memberList)
	body := container.NewHSplit(r.chat.root, people)
	body.Offset = 0.66

	// ---- voice bar (only while in voice) ----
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
	r.voiceBar = container.NewVBox(
		widget.NewSeparator(),
		container.NewBorder(nil, nil, container.NewHBox(r.micBtn, r.deafBtn), settings,
			container.NewBorder(nil, nil, widget.NewLabel("Mikrofon:"), nil, vcenter(r.meter))),
		r.voiceInfo,
		r.voiceWarn,
	)
	r.voiceBar.Hide()

	r.root = container.NewBorder(
		container.NewVBox(r.picker, header, widget.NewSeparator()),
		r.voiceBar, nil, nil, body)
	r.chat.setEnabled(false)
	return r
}

func (r *roomUI) steamReady() { r.refresh() }

// friendsChanged is kept for the friend list refresh (nothing to show here).
func (r *roomUI) friendsChanged([]friend) {}

// show switches to one server's chat.
func (r *roomUI) show(where int) {
	r.sel = where
	r.refresh()
}

// refresh redraws everything from the current state.
func (r *roomUI) refresh() {
	u := r.u
	if !u.steamReady {
		r.title.SetText("Steam'e bağlanılıyor...")
		return
	}
	r.v = voiceSnapshot()
	r.sess = sessionSnapshot()
	connected := r.sess.State == sessMember
	if connected {
		r.picker.Options = []string{pickMine, r.sess.HostName + " sunucusu"}
		if r.sel == chatThere {
			r.picker.Selected = r.picker.Options[1]
		}
		r.picker.Show()
	} else {
		r.sel = chatMine
		r.picker.Selected = pickMine
		r.picker.Hide()
	}
	if r.sel == chatMine {
		r.picker.Selected = pickMine
	}
	r.picker.Refresh()
	// the option text changes with the host's name; map it back
	r.picker.OnChanged = func(s string) {
		if s == pickMine {
			r.sel = chatMine
		} else {
			r.sel = chatThere
		}
		r.refresh()
	}

	if r.sel == chatMine {
		r.title.SetText("Benim sunucum")
		r.inviteBtn.Show()
		r.members = myServerMembers()
		r.chat.show("mine", serverChat())
		switch {
		case r.v.MyOpen:
			r.status.SetText("Sesli sohbet açık  •  sohbet her zaman açık")
			r.voiceBtn.SetText("Sesli sohbeti kapat")
			r.voiceBtn.SetIcon(theme.VolumeMuteIcon())
			r.voiceBtn.Importance = widget.DangerImportance
			r.voiceBtn.OnTapped = u.closeMyVoice
		default:
			r.status.SetText("Sesli sohbet kapalı  •  sunucuna bağlı herkes buradan yazışabilir")
			r.voiceBtn.SetText("Sesli sohbeti aç")
			r.voiceBtn.SetIcon(theme.VolumeUpIcon())
			r.voiceBtn.Importance = widget.HighImportance
			r.voiceBtn.OnTapped = u.openMyVoice
		}
		r.voiceBtn.Show()
	} else {
		r.title.SetText(r.sess.HostName + " sunucusu")
		r.inviteBtn.Hide()
		r.members = nil
		for _, p := range r.sess.People {
			r.members = append(r.members, roomMember{ID: p.ID, Name: p.Name, Host: p.Host, Voice: p.Voice, Muted: p.Muted})
		}
		r.chat.show(fmt.Sprint("there", r.sess.Host), r.sess.Chat)
		switch {
		case r.v.At == voiceThere:
			r.status.SetText("Sesli sohbetedesin")
			r.voiceBtn.SetText("Sesten ayrıl")
			r.voiceBtn.SetIcon(theme.LogoutIcon())
			r.voiceBtn.Importance = widget.DangerImportance
			r.voiceBtn.OnTapped = exitVoice
			r.voiceBtn.Show()
		case r.sess.HostVoice:
			r.status.SetText("Sesli sohbet açık")
			r.voiceBtn.SetText("Sesli sohbete katıl")
			r.voiceBtn.SetIcon(theme.VolumeUpIcon())
			r.voiceBtn.Importance = widget.HighImportance
			r.voiceBtn.OnTapped = func() { u.joinVoice(r.sess.Host) }
			r.voiceBtn.Show()
		default:
			r.status.SetText("Sesli sohbet açık değil  •  " + r.sess.HostName + " açınca buradan katılabilirsin")
			r.voiceBtn.Hide()
		}
	}
	r.voiceBtn.Refresh()
	r.chat.setEnabled(r.sel == chatMine || connected)
	r.memberList.Refresh()

	inHere := (r.sel == chatMine && r.v.At == voiceMine) || (r.sel == chatThere && r.v.At == voiceThere)
	if inHere {
		r.voiceBar.Show()
	} else {
		r.voiceBar.Hide()
	}
	tab := "Sunucu sohbeti"
	if r.v.At != voiceNowhere {
		tab = "Sunucu sohbeti (seste)"
	}
	if u.roomTb != nil && u.roomTb.Text != tab {
		u.roomTb.Text = tab
		u.tabs.Refresh()
	}
	r.updateVoice()
}

// chatLine arrived for one server.
func (r *roomUI) addChat(where int, l chatLine) {
	if where == r.sel {
		r.chat.add(l)
	}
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
	mic := "Windows varsayılan mikrofonu"
	switch in {
	case "":
	case micSteamKey:
		mic = "Steam mikrofonu"
	default:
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

// meterValue maps a level in dBFS to 0..1 for a level bar.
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

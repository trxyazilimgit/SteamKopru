package main

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const choiceOther = "Diğer (portu kendim gireceğim)"

// shareUI is the "Sunucum" (my server) tab. My SteamKopru works like a
// server friends connect to: here I share a game's ports, open or close my
// voice room, and see everyone connected (ping, route, add friend, kick).
type shareUI struct {
	u    *ui
	root fyne.CanvasObject

	setup   *fyne.Container // shown while not sharing
	active  *fyne.Container // shown while sharing
	game    *widget.Select
	port    *widget.Entry
	proto   *widget.Select
	single  *fyne.Container // port + protocol fields (one-row games)
	multi   *widget.Label   // summary for games with several port rows
	note    *widget.Label
	start   *widget.Button
	options map[string][]rowSpec // select label -> rows
	titles  map[string]string    // select label -> game name
	custom  []string             // "Özel: ..." entries made with the port editor

	sharing  bool
	title    string
	rows     []rowSpec
	nowTitle *canvas.Text
	nowPorts *widget.Label
	scanning bool

	voiceText *widget.Label
	voiceOpen *widget.Button
	voiceGo   *widget.Button
	peopleHdr *widget.Label
	people    *peopleList
	chat      *chatPanel
}

func newShareUI(u *ui) *shareUI {
	s := &shareUI{u: u, options: map[string][]rowSpec{}, titles: map[string]string{}}

	s.game = widget.NewSelect(nil, s.choose)
	s.game.PlaceHolder = "Oyun seç..."
	rescan := widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), s.rescan)
	s.port = widget.NewEntry()
	s.port.SetPlaceHolder("ör. 25565")
	s.proto = widget.NewSelect(protoOptions, nil)
	s.proto.SetSelected("TCP")
	s.single = container.NewBorder(nil, nil, widget.NewLabel("Port:"), container.NewHBox(widget.NewLabel("Protokol:"), s.proto), s.port)
	s.multi = widget.NewLabel("")
	s.multi.Wrapping = fyne.TextWrapWord
	s.note = hint("")
	more := widget.NewButtonWithIcon("Birden fazla port...", theme.DocumentCreateIcon(), func() {
		u.editShares(s.currentRows(), func(rs []rowSpec) {
			if len(rs) == 0 {
				return
			}
			label := "Özel: " + rowsLabel(rs)
			if _, ok := s.options[label]; !ok {
				s.custom = append(s.custom, label)
				s.game.Options = append([]string{label}, s.game.Options...)
			}
			s.options[label], s.titles[label] = rs, "Oyun"
			s.game.SetSelected(label)
		})
	})
	more.Importance = widget.LowImportance
	s.start = widget.NewButtonWithIcon("Paylaşımı başlat", theme.MediaPlayIcon(), s.startSharing)
	s.start.Importance = widget.HighImportance
	s.start.Disable()

	s.setup = container.NewVBox(
		bold("Hangi oyunu paylaşmak istiyorsun?"),
		container.NewBorder(nil, nil, nil, rescan, s.game),
		s.single, s.multi, s.note,
		gap(6),
		s.start,
		container.NewHBox(more),
		gap(10),
		hint("Önce oyununda dünyayı ya da sunucuyu başlat. Çalışan oyunlar listenin en üstünde \"bulundu\" olarak görünür."),
	)

	// ---- while sharing ----
	s.nowTitle = canvas.NewText("", theme.Color(theme.ColorNameSuccess))
	s.nowTitle.TextSize = 20
	s.nowTitle.TextStyle = fyne.TextStyle{Bold: true}
	s.nowPorts = widget.NewLabel("")
	stop := widget.NewButtonWithIcon("Paylaşımı durdur", theme.MediaStopIcon(), s.stopSharing)
	stop.Importance = widget.DangerImportance
	s.active = container.NewVBox(
		container.NewBorder(nil, nil, nil, stop, s.nowTitle),
		s.nowPorts,
		hint("Sunucuna bağlanan herkes bu oyunun adresini kendiliğinden alır."),
	)
	s.active.Hide()

	// ---- voice room ----
	s.voiceText = widget.NewLabel("")
	s.voiceText.Wrapping = fyne.TextWrapWord
	s.voiceOpen = widget.NewButtonWithIcon("Sesli odayı aç", theme.VolumeUpIcon(), func() { u.openMyVoice() })
	s.voiceOpen.Importance = widget.HighImportance
	s.voiceOpen.Disable()
	s.voiceGo = widget.NewButtonWithIcon("Odaya git", theme.NavigateNextIcon(), func() { u.tabs.Select(u.roomTb) })
	voice := container.NewVBox(
		bold("Sesli sohbet odası"),
		container.NewBorder(nil, nil, nil, container.NewHBox(s.voiceGo, s.voiceOpen), s.voiceText),
	)

	// ---- people ----
	s.peopleHdr = bold("Sunucuna bağlı kişiler")
	s.people = newPeopleList(u, true, "Henüz kimse bağlanmadı. Arkadaşların seni \"Arkadaşa bağlan\" sekmesinde görür ya da davet ettiğinde tek tıkla gelir.")
	inviteBtn := widget.NewButtonWithIcon("Arkadaş davet et", theme.MailSendIcon(), func() { u.inviteDialog(inviteGame) })
	people := container.NewVBox(container.NewBorder(nil, nil, nil, inviteBtn, s.peopleHdr), s.people.box)

	s.fillOptions(nil)
	if last := u.prefs.String("share_choice"); last != "" {
		for _, o := range s.game.Options {
			if o == last {
				s.game.SetSelected(o)
			}
		}
	}
	if s.game.Selected == "" {
		s.game.SetSelected(presets[0].Name)
	}
	s.chat = newChatPanel("Sunucu sohbeti", "Sunucuna bağlı herkese yaz...", func(t string) { sendChat(chatMine, t) })
	s.chat.setEnabled(false)
	split := container.NewHSplit(container.NewVScroll(container.NewVBox(
		container.NewStack(s.setup, s.active),
		widget.NewSeparator(),
		voice,
		widget.NewSeparator(),
		people,
	)), container.NewPadded(s.chat.root))
	split.Offset = 0.6
	s.root = split
	s.people.set(nil)
	s.updateVoice()
	return s
}

func (s *shareUI) steamReady() {
	s.start.Enable()
	s.voiceOpen.Enable()
	s.chat.setEnabled(true)
	s.chat.show("mine", serverChat())
	s.rescan()
}

// updateVoice shows my voice room's state.
func (s *shareUI) updateVoice() {
	v := voiceSnapshot()
	switch {
	case v.MyOpen:
		n := len(v.Members)
		s.voiceText.SetText(fmt.Sprintf("Açık  •  odada %d kişi. Sunucuna bağlı olanlar katılabilir.", n))
		s.voiceOpen.SetText("Odayı kapat")
		s.voiceOpen.Importance = widget.DangerImportance
		s.voiceOpen.OnTapped = s.u.closeMyVoice
		s.voiceGo.Show()
	default:
		s.voiceText.SetText("Kapalı. İstersen aç: sunucuna bağlı arkadaşların sesli konuşabilir. Yazılı sohbet (sağda) oda kapalıyken de çalışır.")
		s.voiceOpen.SetText("Sesli odayı aç")
		s.voiceOpen.Importance = widget.HighImportance
		s.voiceOpen.OnTapped = s.u.openMyVoice
		s.voiceGo.Hide()
	}
	s.voiceOpen.Refresh()
}

func (s *shareUI) onShow() {
	if !s.sharing {
		s.rescan()
	}
}

// fillOptions builds the game list: found games first, then all presets.
func (s *shareUI) fillOptions(found []detectedGame) {
	keep := s.game.Selected
	oldOpts, oldTitles := s.options, s.titles
	s.options, s.titles = map[string][]rowSpec{}, map[string]string{}
	var opts []string
	for _, label := range s.custom {
		s.options[label], s.titles[label] = oldOpts[label], oldTitles[label]
		opts = append(opts, label)
	}
	for _, g := range found {
		label := fmt.Sprintf("%s — bulundu (%s)", g.Name, g.Why)
		var rs []rowSpec
		for _, r := range g.Rows {
			rs = append(rs, rowSpec{r.Ports, r.Proto, g.Name})
		}
		s.options[label], s.titles[label] = rs, g.Name
		opts = append(opts, label)
	}
	for _, p := range presets {
		var rs []rowSpec
		for _, r := range p.Rows {
			rs = append(rs, rowSpec{r.Ports, r.Proto, p.Name})
		}
		s.options[p.Name], s.titles[p.Name] = rs, p.Name
		opts = append(opts, p.Name)
	}
	opts = append(opts, choiceOther)
	s.game.Options = opts
	s.game.Refresh()
	switch {
	case len(found) > 0 && !strings.HasPrefix(keep, "Özel: "):
		s.game.SetSelected(opts[len(s.custom)]) // a running game is the best guess
	case keep != "":
		if _, ok := s.options[keep]; ok || keep == choiceOther {
			s.game.SetSelected(keep)
		}
	}
}

// choose fills the port fields from the selected game.
func (s *shareUI) choose(sel string) {
	s.note.SetText("")
	if sel == choiceOther {
		s.port.SetText("")
		s.proto.SetSelected("TCP")
		s.single.Show()
		s.multi.Hide()
		s.note.SetText("Oyununun kullandığı portu yaz. Birden fazla port için \"Birden fazla port...\"a bas.")
		return
	}
	rs := s.options[sel]
	if len(rs) == 1 {
		s.port.SetText(rs[0].Ports)
		s.proto.SetSelected(share{Proto: rs[0].Proto}.protoLabel())
		s.single.Show()
		s.multi.Hide()
	} else {
		s.multi.SetText("Portlar: " + rowsLabel(rs))
		s.single.Hide()
		s.multi.Show()
	}
	if p, ok := findPreset(s.titles[sel]); ok && p.Note != "" && !strings.Contains(sel, "— bulundu") {
		s.note.SetText(p.Note)
	}
	s.u.prefs.SetString("share_choice", sel)
}

// currentRows is what would be shared with the current fields.
func (s *shareUI) currentRows() []rowSpec {
	sel := s.game.Selected
	rs := s.options[sel]
	if sel == choiceOther || len(rs) <= 1 {
		name := s.titles[sel]
		if sel == choiceOther {
			name = ""
		}
		if strings.TrimSpace(s.port.Text) == "" {
			return nil
		}
		return []rowSpec{{strings.TrimSpace(s.port.Text), protoFromLabel(s.proto.Selected), name}}
	}
	return rs
}

func (s *shareUI) rescan() {
	if s.scanning || s.sharing {
		return
	}
	s.scanning = true
	go func() {
		found := detectGames(listeningPorts())
		fyne.Do(func() {
			s.scanning = false
			s.fillOptions(found)
		})
	}()
}

func (s *shareUI) startSharing() {
	u := s.u
	if !u.steamReady {
		return
	}
	rows := s.currentRows()
	if len(rows) == 0 {
		dialog.ShowInformation("Port gerekli", "Paylaşılacak portu yaz.", u.w)
		return
	}
	shares, err := expandRows(rows)
	if err != nil {
		dialog.ShowError(err, u.w)
		return
	}
	title := s.titles[s.game.Selected]
	if title == "" {
		title = "Oyun"
	}
	doStart := func() {
		if err := startHost(shares); err != nil {
			dialog.ShowError(err, u.w)
			return
		}
		setSharePresence(title)
		s.sharing, s.title, s.rows = true, title, rows
		s.nowTitle.Text = title + " paylaşılıyor"
		s.nowTitle.Refresh()
		s.nowPorts.SetText(rowsLabel(rows))
		s.setup.Hide()
		s.active.Show()
		s.tick()
	}
	if missing := notRunning(rows); len(missing) > 0 {
		dialog.ShowConfirm("Oyun çalışıyor mu?",
			fmt.Sprintf("%s portunda çalışan bir oyun/sunucu görünmüyor.\n\nÖnce oyunda dünyayı ya da sunucuyu başlatman gerekir. Yine de paylaşım başlasın mı? (Oyunu sonra da açabilirsin.)", strings.Join(missing, ", ")),
			func(ok bool) {
				if ok {
					doStart()
				}
			}, u.w)
		return
	}
	doStart()
}

func (s *shareUI) stopSharing() {
	stopHost()
	s.sharing = false
	s.active.Hide()
	s.setup.Show()
	setSharePresence("")
	s.rescan()
}

// tick refreshes the people list (ping, route) every second.
func (s *shareUI) tick() {
	if !s.u.steamReady {
		return
	}
	peers := serverPeers()
	s.people.set(peers)
	hdr := "Sunucuna bağlı kişiler"
	if len(peers) > 0 {
		hdr += fmt.Sprintf(" (%d)", len(peers))
	}
	if s.peopleHdr.Text != hdr {
		s.peopleHdr.SetText(hdr)
	}
	tab := "Sunucum"
	if len(peers) > 0 {
		tab = fmt.Sprintf("Sunucum (%d)", len(peers))
	}
	if s.u.shareTab.Text != tab {
		s.u.shareTab.Text = tab
		s.u.tabs.Refresh()
	}
}

func rowsLabel(rs []rowSpec) string {
	parts := make([]string, len(rs))
	for i, r := range rs {
		parts[i] = fmt.Sprintf("%s/%s", r.Ports, share{Proto: r.Proto}.protoLabel())
	}
	return strings.Join(parts, ", ")
}

// notRunning lists the rows whose first port nobody is listening on.
func notRunning(rows []rowSpec) []string {
	tcp, udp := map[int]bool{}, map[int]bool{}
	for _, l := range listeningPorts() {
		if l.Proto == protoTCP {
			tcp[l.Port] = true
		} else {
			udp[l.Port] = true
		}
	}
	var out []string
	for _, r := range rows {
		ps, err := parsePortSpec(r.Ports)
		if err != nil {
			continue
		}
		p := ps[0]
		var ok bool
		switch r.Proto {
		case protoUDP:
			ok = udp[p]
		case protoBoth:
			ok = tcp[p] || udp[p]
		default:
			ok = tcp[p]
		}
		if !ok {
			out = append(out, fmt.Sprintf("%s/%s", r.Ports, share{Proto: r.Proto}.protoLabel()))
		}
	}
	return out
}

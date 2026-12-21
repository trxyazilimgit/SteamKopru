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

// connectUI is the "connect to a friend" tab. A friend's SteamKopru is like
// a server: connecting gives you their shared game ports, shows who else is
// there, and lets you into their voice room if they opened one.
type connectUI struct {
	u    *ui
	root fyne.CanvasObject

	pick      *fyne.Container // not connected: friends + invite box
	busy      *fyne.Container // connecting...
	done      *fyne.Container // connected
	servers   *fyne.Container
	entry     *widget.Entry
	go_       *widget.Button
	busyLabel *widget.Label

	title     *widget.Label
	link      *widget.Label
	addrs     *fyne.Container
	voiceText *widget.Label
	voiceBtn  *widget.Button
	people    *peopleList

	v        sessionView
	addrSig  string
	chat     *chatPanel
	front    fyne.CanvasObject // pick / busy
	doneView fyne.CanvasObject // connected: details + chat
}

func newConnectUI(u *ui) *connectUI {
	c := &connectUI{u: u}
	c.servers = container.NewVBox()
	c.entry = widget.NewEntry()
	c.entry.SetPlaceHolder("Davet bağlantısı ya da SteamID")
	c.go_ = widget.NewButtonWithIcon("Bağlan", theme.LoginIcon(), func() {
		id, err := parseInvite(c.entry.Text)
		if err != nil {
			dialog.ShowError(err, u.w)
			return
		}
		if linkKind(c.entry.Text) == inviteVoice {
			u.joinVoice(id)
		} else {
			c.connect(id)
		}
	})
	c.go_.Disable()
	c.entry.OnSubmitted = func(string) { c.go_.OnTapped() }
	c.pick = container.NewVBox(
		bold("SteamKöprü'sü açık arkadaşların"),
		hint("Bir arkadaşına bağlanınca paylaştığı oyunun adresini alırsın; sesli sohbet odası açıksa ona da katılabilirsin."),
		c.servers,
		widget.NewSeparator(),
		bold("Davet bağlantısı ya da SteamID ile bağlan"),
		container.NewBorder(nil, nil, nil, c.go_, c.entry),
	)

	c.busyLabel = widget.NewLabel("")
	cancel := widget.NewButtonWithIcon("Vazgeç", theme.CancelIcon(), leaveServer)
	c.busy = container.NewVBox(c.busyLabel, widget.NewProgressBarInfinite(),
		hint("Arkadaşının SteamKöprü'de onay vermesi gerekebilir."), container.NewHBox(cancel))
	c.busy.Hide()

	c.title = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	c.title.SizeName = theme.SizeNameSubHeadingText
	c.title.Truncation = fyne.TextTruncateEllipsis
	c.link = widget.NewLabel("")
	c.addrs = container.NewVBox()
	c.voiceText = widget.NewLabel("")
	c.voiceText.Wrapping = fyne.TextWrapWord
	c.voiceBtn = widget.NewButtonWithIcon("Sesli odaya katıl", theme.VolumeUpIcon(), func() { u.joinVoice(c.v.Host) })
	c.voiceBtn.Importance = widget.HighImportance
	c.people = newPeopleList(u, false, "")
	disc := widget.NewButtonWithIcon("Bağlantıyı kes", theme.CancelIcon(), leaveServer)
	disc.Importance = widget.DangerImportance
	c.done = container.NewVBox(
		container.NewBorder(nil, nil, nil, disc, c.title),
		c.link,
		widget.NewSeparator(),
		bold("Oyun"),
		c.addrs,
		widget.NewSeparator(),
		bold("Sesli sohbet"),
		container.NewBorder(nil, nil, nil, c.voiceBtn, c.voiceText),
		widget.NewSeparator(),
		bold("Sunucudakiler"),
		c.people.box,
	)
	c.done.Hide()

	c.chat = newChatPanel("Sunucu sohbeti", "Sunucudakilere yaz...", func(t string) { sendChat(chatThere, t) })
	split := container.NewHSplit(container.NewVScroll(c.done), container.NewPadded(c.chat.root))
	split.Offset = 0.6
	c.doneView = split
	c.doneView.Hide()
	c.front = container.NewVScroll(container.NewStack(c.pick, c.busy))

	c.friendsChanged(nil)
	c.root = container.NewStack(c.front, c.doneView)
	return c
}

func (c *connectUI) steamReady() { c.go_.Enable() }

// friendsChanged lists friends running SteamKopru (sharing / voice first).
func (c *connectUI) friendsChanged(all []friend) {
	c.servers.Objects = nil
	for _, f := range all {
		if !f.inApp && !f.sharing && !f.roomOpen {
			continue
		}
		id := f.id
		b := widget.NewButtonWithIcon("Bağlan", theme.LoginIcon(), func() { c.connect(id) })
		b.Importance = widget.HighImportance
		var what []string
		if f.sharing {
			g := f.game
			if g == "" {
				g = "oyun"
			}
			what = append(what, g+" paylaşıyor")
		}
		if f.roomOpen {
			s := "sesli oda açık"
			if f.roomCount > 0 {
				s += fmt.Sprintf(" (%d kişi)", f.roomCount)
			}
			what = append(what, s)
		}
		text := f.name
		if len(what) > 0 {
			text += "  —  " + strings.Join(what, ", ")
		}
		l := widget.NewLabel(text)
		l.Truncation = fyne.TextTruncateEllipsis
		c.servers.Add(container.NewBorder(nil, nil, nil, b, l))
	}
	if len(c.servers.Objects) == 0 {
		c.servers.Add(hint("Şu an SteamKöprü'sü açık arkadaşın görünmüyor. Eski sürüm kullanan arkadaşlar burada görünmez; onlara soldaki listeden adına tıklayıp \"Sunucusuna bağlan\" ile bağlanabilirsin."))
	}
	c.servers.Refresh()
}

func (c *connectUI) show(which *fyne.Container) {
	for _, x := range []*fyne.Container{c.pick, c.busy, c.done} {
		if x == which {
			x.Show()
		} else {
			x.Hide()
		}
	}
	if which == c.done {
		c.front.Hide()
		c.doneView.Show()
	} else {
		c.doneView.Hide()
		c.front.Show()
	}
}

// connect joins a friend's server.
func (c *connectUI) connect(id uint64) {
	u := c.u
	if !u.steamReady {
		return
	}
	u.tabs.Select(u.connectTab)
	if c.v.State != sessNone && c.v.Host != id {
		name := c.v.HostName
		dialog.ShowConfirm("Başka sunucuya geç", name+" ile bağlantın kesilip yeni arkadaşına bağlanılsın mı?", func(ok bool) {
			if ok {
				u.switchTo = id
				leaveServer()
			}
		}, u.w)
		return
	}
	if err := joinServer(id); err != nil {
		dialog.ShowError(err, u.w)
	}
}

// update redraws from the session state (on every change and every second).
func (c *connectUI) update(v sessionView) {
	c.v = v
	tab := "Arkadaşa bağlan"
	switch v.State {
	case sessNone:
		c.show(c.pick)
	case sessJoining:
		c.busyLabel.SetText(v.HostName + " adlı arkadaşının sunucusuna bağlanılıyor...")
		c.show(c.busy)
	default:
		tab = "Arkadaşa bağlan (bağlı)"
		c.title.SetText(v.HostName + " adlı arkadaşının sunucusuna bağlısın")
		c.renderAddrs(v)
		c.renderVoice(v)
		c.chat.show(fmt.Sprint(v.Host), v.Chat)
		c.chat.setEnabled(v.State == sessMember)
		if v.State == sessLegacy {
			c.people.empty = "Arkadaşın SteamKöprü'nün eski sürümünü kullanıyor: sunucudakiler ve sesli oda görünmez, sadece oyun bağlantısı çalışır."
			c.people.set(nil)
		} else {
			c.people.set(v.People)
		}
		c.tick()
		c.show(c.done)
	}
	if c.u.connectTab.Text != tab {
		c.u.connectTab.Text = tab
		c.u.tabs.Refresh()
	}
}

// tick refreshes ping and route.
func (c *connectUI) tick() {
	if c.v.State != sessMember && c.v.State != sessLegacy {
		return
	}
	v := sessionSnapshot()
	if v.State != c.v.State {
		return
	}
	if len(v.People) > 0 && v.People[0].HasLink && v.People[0].Ping >= 0 {
		h := v.People[0]
		c.link.SetText(fmt.Sprintf("Bağlantı %s  •  Ping %d ms  •  %s", quality(h.Ping), h.Ping, h.Route))
	} else if v.State == sessLegacy {
		c.link.SetText("Ping ve bağlantı türü üstteki çubukta ve Bağlantılar penceresinde görünür.")
	} else {
		c.link.SetText("")
	}
	if v.State == sessMember {
		c.people.set(v.People)
	}
}

func (c *connectUI) renderAddrs(v sessionView) {
	sig := fmt.Sprint(v.Maps, v.MapErr, len(v.Shares))
	if sig == c.addrSig {
		return
	}
	c.addrSig = sig
	c.addrs.Objects = nil
	switch {
	case v.MapErr != "":
		w := widget.NewLabel("Oyun portları açılamadı: " + v.MapErr)
		w.Wrapping = fyne.TextWrapWord
		w.Importance = widget.WarningImportance
		c.addrs.Add(w)
	case len(v.Shares) == 0 && v.State == sessMember:
		c.addrs.Add(hint(v.HostName + " şu an oyun paylaşmıyor. Paylaşımı başlatınca adres burada kendiliğinden çıkar."))
	case len(v.Maps) == 0:
		c.addrs.Add(hint("Oyun portları hazırlanıyor..."))
	default:
		game := v.Maps[0].share.Name
		if game != "" {
			c.addrs.Add(widget.NewLabel(game + " — oyunda bu adrese bağlan:"))
		} else {
			c.addrs.Add(widget.NewLabel("Oyunda bu adrese bağlan:"))
		}
		mc := false
		for i, m := range v.Maps {
			if i == 5 {
				c.addrs.Add(hint(fmt.Sprintf("...ve %d port daha (aynı numaralarla açıldı).", len(v.Maps)-5)))
				break
			}
			local := m.LocalTCP
			if local == 0 {
				local = m.LocalUDP
			}
			addr := fmt.Sprintf("localhost:%d", local)
			big := canvas.NewText(addr, theme.Color(theme.ColorNamePrimary))
			big.TextSize = 24
			big.TextStyle = fyne.TextStyle{Bold: true, Monospace: true}
			cp := widget.NewButtonWithIcon("Kopyala", theme.ContentCopyIcon(), func() { c.u.a.Clipboard().SetContent(addr) })
			extra := ""
			if local != m.Port {
				extra = fmt.Sprintf("(arkadaşında %d; senin bilgisayarında o port dolu olduğu için farklı)", m.Port)
			}
			c.addrs.Add(container.NewBorder(nil, nil, nil, cp, container.NewHBox(big, container.NewCenter(hint(extra)))))
			if strings.Contains(strings.ToLower(m.share.Name), "minecraft") {
				mc = true
			}
		}
		if mc {
			c.addrs.Add(hint("Minecraft: Çok Oyunculu > Doğrudan Bağlantı > bu adresi yaz."))
		} else {
			c.addrs.Add(hint("Oyunda \"IP ile bağlan / Doğrudan bağlan\" kısmına bu adresi yaz."))
		}
	}
	c.addrs.Refresh()
}

func (c *connectUI) renderVoice(v sessionView) {
	at := voiceSnapshot().At
	switch {
	case v.State == sessLegacy:
		c.voiceText.SetText("Arkadaşının sürümünde sesli sohbet yok.")
		c.voiceBtn.Hide()
	case at == voiceThere:
		c.voiceText.SetText("Sesli sohbet odasındasın.")
		c.voiceBtn.SetText("Odaya git")
		c.voiceBtn.OnTapped = func() { c.u.tabs.Select(c.u.roomTb) }
		c.voiceBtn.Show()
	case v.HostVoice:
		c.voiceText.SetText(v.HostName + " sesli sohbet odasını açtı.")
		c.voiceBtn.SetText("Sesli odaya katıl")
		c.voiceBtn.OnTapped = func() { c.u.joinVoice(c.v.Host) }
		c.voiceBtn.Show()
	default:
		c.voiceText.SetText("Sesli sohbet odası açık değil. " + v.HostName + " odayı açınca buradan katılabilirsin.")
		c.voiceBtn.Hide()
	}
}

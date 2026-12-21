package main

import (
	"fmt"
	"image/color"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// ui holds the main window: a narrow friend list on the left (can be hidden)
// and three tabs: my server (share a game, my voice room, who's connected),
// connect to a friend's server, and the voice room I'm in.
type ui struct {
	a     fyne.App
	w     fyne.Window
	prefs fyne.Preferences

	steamReady bool
	foreground bool
	pending    invite
	notifyOn   atomic.Bool

	who, conn *widget.Label
	idleConn  string

	side   *sideUI
	share  *shareUI
	client *connectUI
	room   *roomUI

	tabs                         *container.AppTabs
	shareTab, connectTab, roomTb *container.TabItem

	switchTo  uint64 // connect here once the current session has closed
	wantVoice uint64 // enter this host's voice room once connected

	logLines []string
	logBox   *widget.Entry

	logWin, connWin, setWin fyne.Window
	setTabs                 *container.AppTabs
	voiceSetTab             *container.TabItem
	refreshConns            func()
	refreshAllowed          func()
	checkUpdates            func(manual bool)
}

func newUI() *ui {
	u := &ui{}
	u.a = app.NewWithID("com.steamkopru.app")
	u.prefs = u.a.Preferences()
	u.a.SetIcon(appIcon)
	u.w = u.a.NewWindow("SteamKöprü")
	u.w.SetIcon(appIcon)
	u.w.Resize(fyne.NewSize(900, 620))
	u.foreground = true
	u.a.Lifecycle().SetOnEnteredForeground(func() { u.foreground = true })
	u.a.Lifecycle().SetOnExitedForeground(func() { u.foreground = false })

	u.logBox = widget.NewMultiLineEntry()
	u.logBox.Wrapping = fyne.TextWrapWord
	u.logBox.Disable()
	logSink = func(s string) {
		fyne.Do(func() {
			u.logLines = append(u.logLines, s)
			if len(u.logLines) > 300 {
				u.logLines = u.logLines[len(u.logLines)-300:]
			}
			u.logBox.SetText(strings.Join(u.logLines, "\n"))
			u.logBox.CursorRow = len(u.logLines)
			u.logBox.Refresh()
		})
	}

	u.notifyOn.Store(u.prefs.BoolWithFallback("notify", true))
	notifyFn = func(title, body string) {
		if u.notifyOn.Load() {
			showToast(title, body)
		}
	}

	setAccessMode(u.prefs.StringWithFallback("access_mode", accessFriendsAsk))
	setAllowAlways(parseIDList(u.prefs.String("allow_always")))
	askFn = func(remote uint64, name string, friend bool) { fyne.Do(func() { u.askAccess(remote, name, friend) }) }

	voiceSetPTT(u.prefs.BoolWithFallback("voice_ptt", false), u.prefs.IntWithFallback("voice_ptt_key", 0x05))
	voiceSetConfig(u.voiceConfigFromPrefs())
	u.loadVolumes()

	u.idleConn = "Bağlantı yok"
	statusFn = func(ping int32, route string) {
		fyne.Do(func() {
			if ping < 0 {
				u.conn.SetText(u.idleConn)
				return
			}
			u.conn.SetText(fmt.Sprintf("Bağlantı %s  •  %d ms  •  %s", quality(ping), ping, route))
		})
	}
	roomFn = func(ev roomEvent) { fyne.Do(func() { u.onRoomEvent(ev) }) }
	inviteFn = func(from uint64, name, kind, title string) {
		what := "seni sesli odasına davet ediyor"
		if kind == inviteGame {
			what = "seni sunucusuna davet ediyor"
		}
		notifyFn("Davet", name+" "+what)
		fyne.Do(func() { u.showInvite(from, name, kind, title) })
	}

	u.build()
	return u
}

// quality turns a ping into words a player understands.
func quality(ping int32) string {
	switch {
	case ping < 80:
		return "iyi"
	case ping < 160:
		return "orta"
	}
	return "zayıf"
}

func (u *ui) build() {
	u.who = widget.NewLabel("Steam'e bağlanılıyor...")
	u.who.Truncation = fyne.TextTruncateEllipsis
	u.conn = widget.NewLabel(u.idleConn)

	u.side = newSideUI(u)
	u.share = newShareUI(u)
	u.client = newConnectUI(u)
	u.room = newRoomUI(u)

	u.shareTab = container.NewTabItemWithIcon("Sunucum", theme.StorageIcon(), container.NewPadded(u.share.root))
	u.connectTab = container.NewTabItemWithIcon("Arkadaşa bağlan", theme.LoginIcon(), container.NewPadded(u.client.root))
	u.roomTb = container.NewTabItemWithIcon("Sesli sohbet", theme.VolumeUpIcon(), container.NewPadded(u.room.root))
	u.tabs = container.NewAppTabs(u.shareTab, u.connectTab, u.roomTb)
	u.tabs.OnSelected = func(t *container.TabItem) {
		switch t {
		case u.shareTab:
			u.share.onShow()
		case u.connectTab, u.roomTb:
			u.side.refresh()
		}
	}

	logo := canvas.NewImageFromResource(appIcon)
	logo.FillMode = canvas.ImageFillContain
	logo.SetMinSize(fyne.NewSize(30, 30))
	title := canvas.NewText("SteamKöprü", theme.Color(theme.ColorNamePrimary))
	title.TextSize = 18
	title.TextStyle = fyne.TextStyle{Bold: true}
	connsBtn := widget.NewButtonWithIcon("Bağlantılar", theme.ListIcon(), u.showConns)
	logBtn := widget.NewButtonWithIcon("Kayıt", theme.DocumentIcon(), u.showLog)
	setBtn := widget.NewButtonWithIcon("Ayarlar", theme.SettingsIcon(), u.showSettings)
	for _, b := range []*widget.Button{connsBtn, logBtn, setBtn} {
		b.Importance = widget.LowImportance
	}
	sideBox := container.NewHBox(u.side.root, widget.NewSeparator())
	toggle := widget.NewButtonWithIcon("", theme.MenuIcon(), nil)
	toggle.Importance = widget.LowImportance
	setSide := func(hidden bool) {
		if hidden {
			sideBox.Hide()
		} else {
			sideBox.Show()
		}
		u.prefs.SetBool("side_hidden", hidden)
	}
	toggle.OnTapped = func() { setSide(sideBox.Visible()) }
	setSide(u.prefs.Bool("side_hidden"))
	topBar := container.NewBorder(nil, nil, container.NewHBox(toggle, logo, container.NewCenter(title)),
		container.NewHBox(connsBtn, logBtn, setBtn))
	statusBar := container.NewBorder(nil, nil, nil, u.conn, u.who) // the name may shorten, the ping never

	u.w.SetContent(container.NewBorder(
		container.NewVBox(topBar, widget.NewSeparator()),
		container.NewVBox(widget.NewSeparator(), statusBar),
		sideBox,
		nil,
		u.tabs))

	hasTray := false
	if desk, ok := u.a.(desktop.App); ok {
		hasTray = true
		show := fyne.NewMenuItem("Göster", func() { u.w.Show(); u.w.RequestFocus() })
		connsMI := fyne.NewMenuItem("Bağlantılar", u.showConns)
		quit := fyne.NewMenuItem("Çıkış", nil)
		quit.IsQuit = true
		desk.SetSystemTrayMenu(fyne.NewMenu("SteamKöprü", show, connsMI, fyne.NewMenuItemSeparator(), quit))
		desk.SetSystemTrayIcon(appIcon)
		desk.SetSystemTrayWindow(u.w)
	}
	u.w.SetCloseIntercept(func() {
		if !hasTray || !u.steamReady || !u.prefs.BoolWithFallback("tray_close", true) {
			u.a.Quit()
			return
		}
		if u.prefs.Bool("tray_told") {
			u.w.Hide()
			return
		}
		u.prefs.SetBool("tray_told", true)
		d := dialog.NewInformation("Arka planda çalışıyor",
			"SteamKöprü sistem tepsisinde (saatin yanında) çalışmaya devam edecek; paylaşım, sesli oda ve bağlantılar kopmaz.\n\nTamamen kapatmak için tepsideki simgeye sağ tıklayıp \"Çıkış\"ı seç. Bunu Ayarlar'dan kapatabilirsin.", u.w)
		d.SetOnClosed(u.w.Hide)
		d.Show()
	})
	u.a.Lifecycle().SetOnStopped(func() {
		u.steamReady = false
		voiceTestStop()
		voiceStop(false)
		if ifSockets != 0 {
			shutdownCore()
		}
	})
}

func (u *ui) run() {
	listenInstance(func(inv invite) {
		fyne.Do(func() {
			u.w.Show()
			u.w.RequestFocus()
			if inv.ID != 0 {
				u.pending = inv
				u.handlePending()
			}
		})
	})
	go func() {
		if err := registerLinkHandler(); err != nil {
			logf("Davet bağlantıları için kayıt yapılamadı: %v", err)
		}
	}()
	go func() {
		time.Sleep(4 * time.Second)
		fyne.Do(func() {
			if u.prefs.BoolWithFallback("auto_update", true) {
				u.updateChecker()(false)
			}
		})
	}()
	go u.startSteam()
	u.w.ShowAndRun()
}

func (u *ui) startSteam() {
	err := startCore()
	fyne.Do(func() {
		if err != nil {
			u.who.SetText("Steam'e bağlanılamadı")
			d := dialog.NewError(err, u.w)
			d.SetOnClosed(func() { u.a.Quit() })
			d.Show()
			return
		}
		u.steamReady = true
		clearRichPresence()
		u.who.SetText("Steam: " + myName())
		u.share.steamReady()
		u.client.steamReady()
		u.room.steamReady()
		u.side.refresh()
		logf("Steam'e bağlanıldı: %s", myName())
		u.handlePending()
	})
	if err != nil {
		return
	}
	fast := time.NewTicker(time.Second)
	voiceT := time.NewTicker(200 * time.Millisecond)
	slow := time.NewTicker(6 * time.Second)
	for {
		select {
		case <-fast.C:
			fyne.Do(func() {
				if u.connWin != nil && u.refreshConns != nil {
					u.refreshConns()
				}
				u.share.tick()
				u.client.tick()
			})
		case <-voiceT.C:
			fyne.Do(u.room.tick)
		case <-slow.C:
			fyne.Do(u.side.refresh)
		}
	}
}

// onRoomEvent: the server / session / voice room state changed.
func (u *ui) onRoomEvent(ev roomEvent) {
	switch ev.Kind {
	case evChat:
		at := u.room.v.At
		if ev.Where == chatMine {
			u.share.chat.add(ev.Line)
			if at == voiceMine {
				u.room.chat.add(ev.Line)
			}
		} else {
			u.client.chat.add(ev.Line)
			if at == voiceThere {
				u.room.chat.add(ev.Line)
			}
		}
		if !u.foreground && !ev.Line.System && ev.Line.From != selfID {
			notifyFn(ev.Line.Name, ev.Line.Text)
		}
		return
	case evClosed:
		u.wantVoice = 0
		if next := u.switchTo; next != 0 {
			u.switchTo = 0
			defer func() {
				if err := joinServer(next); err != nil {
					dialog.ShowError(err, u.w)
				}
			}()
		} else if ev.Reason != "Bağlantıyı kestin" {
			dialog.ShowInformation("Bağlantı", ev.Reason, u.w)
		}
	case evVoiceClosed:
		if ev.Reason != "Sesli odadan ayrıldın" && ev.Reason != "Sesli odanı kapattın" {
			dialog.ShowInformation("Sesli sohbet", ev.Reason, u.w)
		}
	}
	sess := sessionSnapshot()
	u.client.update(sess)
	if sess.State == sessMember && u.wantVoice == sess.Host {
		u.wantVoice = 0
		if sess.HostVoice {
			if err := enterVoice(); err == nil {
				u.tabs.Select(u.roomTb)
				return // enterVoice sends another update
			}
		} else {
			dialog.ShowInformation("Sesli sohbet", sess.HostName+" adlı arkadaşının sunucusuna bağlandın ama sesli sohbet odası açık değil. Açtığında \"Sesli sohbet\" sekmesinden katılabilirsin.", u.w)
		}
	}
	v := voiceSnapshot()
	switch {
	case v.At != voiceNowhere && !voiceActive():
		if err := voiceStart(); err != nil {
			logf("Ses acilamadi: %v", err)
		}
	case v.At == voiceNowhere && voiceActive():
		voiceStop(false)
	}
	u.room.update(v)
	u.share.updateVoice()
	u.side.list.Refresh()
}

// joinVoice enters a friend's voice room: connects to their server first
// if needed.
func (u *ui) joinVoice(id uint64) {
	if !u.steamReady {
		return
	}
	sess := sessionSnapshot()
	switch {
	case sess.State == sessMember && sess.Host == id:
		if err := enterVoice(); err != nil {
			dialog.ShowInformation("Sesli sohbet", err.Error(), u.w)
			return
		}
		u.tabs.Select(u.roomTb)
	case sess.State == sessJoining && sess.Host == id:
		u.wantVoice = id
	default:
		u.wantVoice = id
		u.client.connect(id)
	}
}

// openMyVoice opens my voice room (leaving one I'm in elsewhere, if asked).
func (u *ui) openMyVoice() {
	if !u.steamReady {
		return
	}
	if voiceSnapshot().At == voiceThere {
		dialog.ShowConfirm("Sesli oda", "Şu an arkadaşının sesli odasındasın. Oradan ayrılıp kendi odanı açmak ister misin?", func(ok bool) {
			if ok {
				exitVoice()
				u.openMyVoice()
			}
		}, u.w)
		return
	}
	if err := openVoiceRoom(); err != nil {
		dialog.ShowError(err, u.w)
		return
	}
	u.tabs.Select(u.roomTb)
}

func (u *ui) closeMyVoice() {
	dialog.ShowConfirm("Odayı kapat", "Sesli odan kapansın mı? Odadakiler sesten çıkar ama sunucuna bağlı kalırlar (oyun bağlantısı kopmaz).", func(ok bool) {
		if ok {
			closeVoiceRoom()
		}
	}, u.w)
}

func (u *ui) handlePending() {
	if !u.steamReady || u.pending.ID == 0 {
		return
	}
	inv := u.pending
	u.pending = invite{}
	requestUserInfo(inv.ID)
	name := displayName(inv.ID)
	u.showInvite(inv.ID, name, inv.Kind, "")
}

// askAccess shows the incoming-connection approval dialog.
func (u *ui) askAccess(remote uint64, name string, friend bool) {
	u.w.Show()
	u.w.RequestFocus()
	rel := "Steam arkadaşın değil"
	if friend {
		rel = "Steam arkadaşın"
	}
	msg := widget.NewLabel(fmt.Sprintf("%s sunucuna bağlanmak istiyor (paylaştığın oyun ve sesli odan).\n%s • SteamID %d", name, rel, remote))
	msg.Wrapping = fyne.TextWrapWord
	var d dialog.Dialog
	answered := false
	answer := func(allow, always bool) {
		if answered {
			return
		}
		answered = true
		d.Hide()
		go func() {
			decideAccess(remote, allow, always)
			if always {
				fyne.Do(u.saveAllow)
			}
		}()
	}
	deny := widget.NewButtonWithIcon("Reddet", theme.CancelIcon(), func() { answer(false, false) })
	once := widget.NewButton("Bu sefer izin ver", func() { answer(true, false) })
	always := widget.NewButtonWithIcon("Her zaman izin ver", theme.ConfirmIcon(), func() { answer(true, true) })
	always.Importance = widget.HighImportance
	d = dialog.NewCustomWithoutButtons("Bağlantı isteği",
		container.NewVBox(msg, widget.NewLabel("Cevap vermek için yaklaşık 1,5 dakikan var."),
			container.NewGridWithColumns(3, deny, once, always)), u.w)
	d.Resize(fyne.NewSize(520, 0))
	d.Show()
}

func (u *ui) saveAllow() {
	ids := allowAlwaysList()
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	u.prefs.SetString("allow_always", strings.Join(parts, ","))
	if u.refreshAllowed != nil {
		u.refreshAllowed()
	}
}

// openSteamURL opens a steam:// (or web) link with the Steam client.
func (u *ui) openSteamURL(s string) {
	if l, err := url.Parse(s); err == nil {
		if err := u.a.OpenURL(l); err != nil {
			dialog.ShowError(fmt.Errorf("bağlantı açılamadı: %v", err), u.w)
		}
	}
}

// addFriend opens Steam's "add friend" prompt for one user.
func (u *ui) addFriend(id uint64) { u.openSteamURL(fmt.Sprintf("steam://friends/add/%d", id)) }

// openAddFriendPage opens Steam's own "Add a Friend" page (friend code,
// search, invite link) inside the Steam client.
func (u *ui) openAddFriendPage() {
	if !u.steamReady {
		return
	}
	u.openSteamURL(fmt.Sprintf("steam://openurl/https://steamcommunity.com/profiles/%d/friends/add", mySteamID()))
}

func (u *ui) copyInvite(kind string, id uint64) {
	link := inviteLink(kind, id)
	u.a.Clipboard().SetContent(link)
	what := "sunucuna bağlanabilir"
	if kind == inviteVoice {
		what = "sesli odana katılabilir"
	}
	dialog.ShowInformation("Davet bağlantısı kopyalandı",
		link+"\n\nArkadaşın bu bağlantıya tıklayarak ya da SteamKöprü'deki kutuya yapıştırarak "+what+".", u.w)
}

// showInvite pops up an invite a friend sent me: one click to join.
func (u *ui) showInvite(from uint64, name, kind, title string) {
	u.w.Show()
	u.w.RequestFocus()
	msg := name + " seni sesli odasına davet ediyor."
	join := func() { u.joinVoice(from) }
	if kind == inviteGame {
		msg = name + " seni sunucusuna davet ediyor"
		if title != "" {
			msg += " (" + title + " paylaşıyor)"
		}
		msg += "."
		join = func() { u.client.connect(from) }
	}
	var d dialog.Dialog
	no := widget.NewButtonWithIcon("Şimdi değil", theme.CancelIcon(), func() { d.Hide() })
	yes := widget.NewButtonWithIcon("Katıl", theme.LoginIcon(), func() { d.Hide(); join() })
	yes.Importance = widget.HighImportance
	l := widget.NewLabel(msg)
	l.Wrapping = fyne.TextWrapWord
	d = dialog.NewCustomWithoutButtons("Davet", container.NewVBox(l, container.NewGridWithColumns(2, no, yes)), u.w)
	d.Resize(fyne.NewSize(420, 0))
	d.Show()
}

// sendInviteTo invites one friend: straight into their SteamKopru if it is
// running, otherwise through the Steam chat (link to paste).
func (u *ui) sendInviteTo(kind string, f friend) {
	title := ""
	if kind == inviteGame {
		title = u.share.title
	}
	fallback := func(reason string) {
		dialog.ShowConfirm("Davet", reason+"\n\nDavet bağlantısını Steam sohbetinden göndermek ister misin? (Bağlantı kopyalanır, sohbete yapıştırman yeterli.)", func(ok bool) {
			if ok {
				u.inviteToSteamChat(kind, f.id)
			}
		}, u.w)
	}
	if !f.inApp {
		fallback(f.name + " şu an SteamKöprü'yü açmamış görünüyor, davet doğrudan ulaşamaz.")
		return
	}
	go func() {
		err := sendInvite(f.id, kind, title)
		fyne.Do(func() {
			if err != nil {
				fallback(err.Error())
				return
			}
			dialog.ShowInformation("Davet gönderildi", f.name+" adlı arkadaşının ekranında davet çıktı; Katıl'a basınca gelecek.", u.w)
		})
	}()
}

// inviteDialog lists friends to invite (SteamKopru users first).
func (u *ui) inviteDialog(kind string) {
	if !u.steamReady {
		return
	}
	var d dialog.Dialog
	list := container.NewVBox()
	add := func(f friend, direct bool) {
		f2 := f
		label := "Davet et"
		if !direct {
			label = "Steam'den gönder"
		}
		b := widget.NewButton(label, func() { d.Hide(); u.sendInviteTo(kind, f2) })
		if direct {
			b.Importance = widget.HighImportance
		}
		l := widget.NewLabel(f.name)
		l.Truncation = fyne.TextTruncateEllipsis
		list.Add(container.NewBorder(nil, nil, nil, b, l))
	}
	n := 0
	for _, f := range u.side.all {
		if f.inApp {
			add(f, true)
			n++
		}
	}
	if n == 0 {
		list.Add(hint("SteamKöprü'yü açmış arkadaşın yok. Çevrimiçi arkadaşlarına bağlantıyı Steam sohbetinden gönderebilirsin:"))
	} else {
		list.Add(widget.NewSeparator())
		list.Add(hint("SteamKöprü'yü açmamış ama çevrimiçi olanlar (bağlantı Steam sohbetine yapıştırılır):"))
	}
	for _, f := range u.side.all {
		if !f.inApp && f.state != 0 {
			add(f, false)
		}
	}
	scroll := container.NewVScroll(list)
	scroll.SetMinSize(fyne.NewSize(380, 300))
	copyBtn := widget.NewButtonWithIcon("Bağlantıyı kopyala", theme.ContentCopyIcon(), func() { d.Hide(); u.copyInvite(kind, mySteamID()) })
	copyBtn.Importance = widget.LowImportance
	title := "Sesli odana davet et"
	if kind == inviteGame {
		title = "Sunucuna davet et"
	}
	d = dialog.NewCustom(title, "Kapat", container.NewBorder(nil, copyBtn, nil, nil, scroll), u.w)
	d.Show()
}

// inviteToSteamChat copies an invite and opens the Steam chat with a friend.
func (u *ui) inviteToSteamChat(kind string, friendID uint64) {
	u.a.Clipboard().SetContent(inviteLink(kind, mySteamID()))
	u.openSteamURL(fmt.Sprintf("steam://friends/message/%d", friendID))
	dialog.ShowInformation("Davet", "Davet bağlantın kopyalandı ve Steam sohbeti açılıyor. Sohbete yapıştırıp (Ctrl+V) gönder.", u.w)
}

func gap(h float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(1, h))
	return r
}

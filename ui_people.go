package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// peopleList shows the people on a server, one row each: name, ping and
// route (direct P2P or Steam relay), voice state, and one-click buttons
// (add friend, volume, kick on my own server).
type peopleList struct {
	u      *ui
	box    *fyne.Container
	rows   map[uint64]*personRow
	sig    string
	owner  bool // my server: kick / block allowed
	empty  string
	people []peerInfo
}

type personRow struct {
	dot       *canvas.Circle
	name, sub *widget.Label
}

func newPeopleList(u *ui, owner bool, empty string) *peopleList {
	return &peopleList{u: u, box: container.NewVBox(), rows: map[uint64]*personRow{}, owner: owner, empty: empty}
}

func personSig(p peerInfo) string {
	return fmt.Sprintf("%d/%t/%t/%t/%t;", p.ID, p.Friend, p.Me, p.Host, p.Legacy)
}

// set shows the people; rows are only rebuilt when someone comes or goes,
// otherwise just their texts change (it is called every second).
func (l *peopleList) set(people []peerInfo) {
	l.people = people
	var sb strings.Builder
	for _, p := range people {
		sb.WriteString(personSig(p))
	}
	if sb.String() != l.sig {
		l.sig = sb.String()
		l.rebuild()
	}
	for _, p := range people {
		if r := l.rows[p.ID]; r != nil {
			r.fill(p, l.owner)
		}
	}
}

func (l *peopleList) rebuild() {
	l.box.Objects = nil
	l.rows = map[uint64]*personRow{}
	if len(l.people) == 0 {
		l.box.Add(hint(l.empty))
		l.box.Refresh()
		return
	}
	for _, p := range l.people {
		p := p
		r := &personRow{dot: canvas.NewCircle(colIdle), name: bold(""), sub: widget.NewLabel("")}
		r.name.Truncation = fyne.TextTruncateEllipsis
		r.sub.Truncation = fyne.TextTruncateEllipsis
		r.sub.SizeName = theme.SizeNameCaptionText
		var btns []fyne.CanvasObject
		if !p.Me && !p.Friend {
			add := widget.NewButtonWithIcon("Arkadaş ekle", theme.ContentAddIcon(), func() { l.u.addFriend(p.ID) })
			add.Importance = widget.HighImportance
			btns = append(btns, add)
		}
		if !p.Me {
			vol := widget.NewButtonWithIcon("", theme.VolumeUpIcon(), func() { l.u.volumeDialog(p.ID, p.Name) })
			vol.Importance = widget.LowImportance
			btns = append(btns, vol)
		}
		if l.owner && !p.Me {
			kick := widget.NewButtonWithIcon("At", theme.LogoutIcon(), func() { l.u.confirmKick(p.ID, p.Name) })
			kick.Importance = widget.DangerImportance
			btns = append(btns, kick)
		}
		if !p.Me {
			var more *widget.Button
			more = widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), func() { l.u.personMenu(p.ID, p.Name, l.owner, more) })
			more.Importance = widget.LowImportance
			btns = append(btns, more)
		}
		dot := container.NewCenter(container.NewGridWrap(fyne.NewSize(12, 12), r.dot))
		row := container.NewBorder(nil, nil, dot, container.NewHBox(btns...), container.NewVBox(r.name, r.sub))
		l.box.Add(row)
		l.rows[p.ID] = r
	}
	l.box.Refresh()
}

func (r *personRow) fill(p peerInfo, owner bool) {
	name := p.Name
	if p.Me {
		name += " (sen)"
	}
	if r.name.Text != name {
		r.name.SetText(name)
	}
	var parts []string
	if p.Host {
		parts = append(parts, "Sunucu sahibi")
	}
	if p.HasLink {
		if p.Ping >= 0 {
			parts = append(parts, fmt.Sprintf("Ping %d ms (%s)", p.Ping, quality(p.Ping)))
		}
		if p.Route != "" {
			parts = append(parts, p.Route)
		}
	}
	switch {
	case p.Voice && p.Muted:
		parts = append(parts, "Sesli odada, mikrofonu kapalı")
	case p.Voice:
		parts = append(parts, "Sesli odada")
	}
	if p.Legacy {
		parts = append(parts, "eski sürüm (sadece oyun)")
	}
	if owner && !p.Since.IsZero() {
		parts = append(parts, fmtDur(time.Since(p.Since))+" önce bağlandı")
	}
	sub := strings.Join(parts, "  •  ")
	if r.sub.Text != sub {
		r.sub.SetText(sub)
	}
	c := colIdle
	if p.Voice {
		c = colSpeaking
	}
	if r.dot.FillColor != c {
		r.dot.FillColor = c
		r.dot.Refresh()
	}
}

// ---------- actions on a person ----------

func (u *ui) personMenu(id uint64, name string, owner bool, anchor fyne.CanvasObject) {
	items := []*fyne.MenuItem{
		fyne.NewMenuItem("Ses seviyesi...", func() { u.volumeDialog(id, name) }),
	}
	if isFriend(id) {
		items = append(items, fyne.NewMenuItem("Steam'de mesaj gönder", func() { u.openSteamURL(fmt.Sprintf("steam://friends/message/%d", id)) }))
	} else {
		items = append(items, fyne.NewMenuItem("Steam'de arkadaş ekle", func() { u.addFriend(id) }))
	}
	items = append(items,
		fyne.NewMenuItem("Steam profili", func() { u.openSteamURL(fmt.Sprintf("https://steamcommunity.com/profiles/%d", id)) }),
		fyne.NewMenuItem("SteamID'sini kopyala", func() { u.a.Clipboard().SetContent(strconv.FormatUint(id, 10)) }),
	)
	if owner {
		items = append(items, fyne.NewMenuItemSeparator(),
			fyne.NewMenuItem("Sunucudan at", func() { u.confirmKick(id, name) }),
			fyne.NewMenuItem("Engelle", func() {
				dialog.ShowConfirm("Engelle", name+" engellensin mi? Sunucundan atılır ve program kapanana kadar tekrar bağlanamaz.", func(ok bool) {
					if ok {
						blockPeer(id)
						u.saveAllow()
					}
				}, u.w)
			}))
	}
	pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(anchor)
	pos.Y += anchor.Size().Height
	widget.ShowPopUpMenuAtPosition(fyne.NewMenu("", items...), u.w.Canvas(), pos)
}

func (u *ui) confirmKick(id uint64, name string) {
	dialog.ShowConfirm("Sunucudan at", name+" sunucundan atılsın mı? Oyun ve sesli oda bağlantısı kesilir (tekrar bağlanabilir; engellemek için menüden \"Engelle\").", func(ok bool) {
		if ok {
			kickPeer(id)
		}
	}, u.w)
}

// volumeDialog sets how loud one person is for me (remembered).
func (u *ui) volumeDialog(id uint64, name string) {
	cur := voiceVolume(id)
	label := widget.NewLabel("")
	set := func(v float64) { label.SetText(fmt.Sprintf("%%%d", int(v*100+0.5))) }
	s := widget.NewSlider(0, 2)
	s.Step = 0.05
	s.SetValue(float64(cur))
	set(float64(cur))
	s.OnChanged = func(v float64) {
		set(v)
		voiceSetVolume(id, float32(v))
	}
	s.OnChangeEnded = func(float64) { u.saveVolumes() }
	reset := widget.NewButton("%100", func() { s.SetValue(1); u.saveVolumes() })
	reset.Importance = widget.LowImportance
	d := dialog.NewCustom(name+" ses seviyesi", "Tamam", container.NewVBox(
		container.NewBorder(nil, nil, nil, container.NewHBox(label, reset), s),
		hint("Sadece senin duyduğunu değiştirir; %0 tamamen susturur.")), u.w)
	d.Resize(fyne.NewSize(400, 0))
	d.Show()
}

func (u *ui) saveVolumes() {
	var parts []string
	for id, v := range voiceVolumes() {
		if v != 1 {
			parts = append(parts, fmt.Sprintf("%d:%.2f", id, v))
		}
	}
	u.prefs.SetString("voice_volumes", strings.Join(parts, ","))
}

func (u *ui) loadVolumes() {
	for _, p := range strings.Split(u.prefs.String("voice_volumes"), ",") {
		id, v, ok := strings.Cut(p, ":")
		if !ok {
			continue
		}
		n, err1 := strconv.ParseUint(id, 10, 64)
		f, err2 := strconv.ParseFloat(v, 32)
		if err1 == nil && err2 == nil && f >= 0 && f <= 2 {
			voiceSetVolume(n, float32(f))
		}
	}
}

package main

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const sideWidth = 210

var (
	colInApp   = color.NRGBA{0x3b, 0xa5, 0x5d, 0xff} // SteamKopru open
	colOnline  = color.NRGBA{0x9a, 0xa0, 0xa6, 0xff}
	colOffline = color.NRGBA{0x5a, 0x5a, 0x5a, 0xff}
)

// sideUI is the narrow friend list on the left.
type sideUI struct {
	u      *ui
	root   fyne.CanvasObject
	all    []friend
	shown  []friend
	list   *widget.List
	search *widget.Entry
}

// friendItem is one single-line row; a tap (left or right) opens its menu
// at the pointer.
type friendItem struct {
	widget.BaseWidget
	s       *sideUI
	f       friend
	dot     *canvas.Circle
	name    *widget.Label
	game    *widget.Icon
	voice   *widget.Icon
	content fyne.CanvasObject
}

func newFriendItem(s *sideUI) *friendItem {
	it := &friendItem{s: s, dot: canvas.NewCircle(colOffline), name: widget.NewLabel(""),
		game: widget.NewIcon(theme.MediaPlayIcon()), voice: widget.NewIcon(theme.VolumeUpIcon())}
	it.name.Truncation = fyne.TextTruncateEllipsis
	dot := container.NewCenter(container.NewGridWrap(fyne.NewSize(10, 10), it.dot))
	icons := container.NewHBox(container.NewGridWrap(fyne.NewSize(16, 16), it.game), container.NewGridWrap(fyne.NewSize(16, 16), it.voice))
	it.content = container.NewBorder(nil, nil, dot, container.NewCenter(icons), it.name)
	it.ExtendBaseWidget(it)
	return it
}

func (it *friendItem) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(it.content)
}

func (it *friendItem) set(f friend) {
	it.f = f
	it.name.SetText(f.name)
	c := colOnline
	switch {
	case f.inApp:
		c = colInApp
	case f.state == 0:
		c = colOffline
	}
	it.dot.FillColor = c
	it.dot.Refresh()
	if f.state == 0 {
		it.name.Importance = widget.LowImportance
	} else {
		it.name.Importance = widget.MediumImportance
	}
	it.name.Refresh()
	show := func(o fyne.CanvasObject, v bool) {
		if v {
			o.Show()
		} else {
			o.Hide()
		}
	}
	show(it.game, f.sharing)
	show(it.voice, f.roomOpen)
}

func (it *friendItem) Tapped(e *fyne.PointEvent)          { it.s.menu(it.f, e.AbsolutePosition) }
func (it *friendItem) TappedSecondary(e *fyne.PointEvent) { it.s.menu(it.f, e.AbsolutePosition) }

func newSideUI(u *ui) *sideUI {
	s := &sideUI{u: u}
	s.list = widget.NewList(
		func() int { return len(s.shown) },
		func() fyne.CanvasObject { return newFriendItem(s) },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if i < len(s.shown) {
				o.(*friendItem).set(s.shown[i])
			}
		},
	)
	s.search = widget.NewEntry()
	s.search.SetPlaceHolder("Ara...")
	s.search.OnChanged = func(string) { s.filter() }
	addBtn := widget.NewButtonWithIcon("Arkadaş ekle", theme.ContentAddIcon(), u.openAddFriendPage)
	width := canvas.NewRectangle(color.Transparent)
	width.SetMinSize(fyne.NewSize(sideWidth, 1))
	s.root = container.NewStack(width, container.NewBorder(
		container.NewVBox(bold("Arkadaşlar"), s.search),
		addBtn, nil, nil, s.list))
	return s
}

func (s *sideUI) refresh() {
	if !s.u.steamReady {
		return
	}
	s.all = allFriends()
	s.filter()
	s.u.client.friendsChanged(s.all)
	s.u.room.friendsChanged(s.all)
}

func (s *sideUI) filter() {
	q := strings.ToLower(strings.TrimSpace(s.search.Text))
	s.shown = nil
	for _, f := range s.all {
		if q == "" || strings.Contains(strings.ToLower(f.name), q) {
			s.shown = append(s.shown, f)
		}
	}
	s.list.Refresh()
}

// menu shows what can be done with a friend, at the pointer.
func (s *sideUI) menu(f friend, at fyne.Position) {
	u := s.u
	if !u.steamReady {
		return
	}
	title := fyne.NewMenuItem(f.name+" — "+stateText(f), nil)
	title.Disabled = true
	items := []*fyne.MenuItem{title, fyne.NewMenuItemSeparator()}
	if f.state != 0 {
		items = append(items, fyne.NewMenuItem("Sunucusuna bağlan", func() { u.client.connect(f.id) }))
	}
	if f.roomOpen {
		items = append(items, fyne.NewMenuItem("Sesli odasına katıl", func() { u.joinVoice(f.id) }))
	}
	if f.state != 0 {
		items = append(items, fyne.NewMenuItem("Sunucuma davet et", func() { u.sendInviteTo(inviteGame, f) }))
		if voiceSnapshot().MyOpen {
			items = append(items, fyne.NewMenuItem("Sesli odama davet et", func() { u.sendInviteTo(inviteVoice, f) }))
		}
	}
	items = append(items,
		fyne.NewMenuItem("Steam'de mesaj gönder", func() { u.openSteamURL(fmt.Sprintf("steam://friends/message/%d", f.id)) }),
		fyne.NewMenuItem("Steam profili", func() { u.openSteamURL(fmt.Sprintf("https://steamcommunity.com/profiles/%d", f.id)) }),
		fyne.NewMenuItem("SteamID'sini kopyala", func() { u.a.Clipboard().SetContent(strconv.FormatUint(f.id, 10)) }),
	)
	widget.ShowPopUpMenuAtPosition(fyne.NewMenu("", items...), u.w.Canvas(), at)
}

func parseIDList(s string) []uint64 {
	var out []uint64
	for _, p := range strings.Split(s, ",") {
		if id, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

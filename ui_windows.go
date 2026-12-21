package main

import (
	"context"
	"fmt"
	"image/color"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// subWindow creates a window that hides instead of closing, so it can be
// reopened with its state.
func (u *ui) subWindow(title string, size fyne.Size, content fyne.CanvasObject, onShow func()) fyne.Window {
	w := u.a.NewWindow(title)
	w.SetIcon(appIcon)
	w.SetContent(content)
	w.Resize(size)
	w.SetCloseIntercept(w.Hide)
	if onShow != nil {
		onShow()
	}
	return w
}

// ================= log =================

func (u *ui) showLog() {
	if u.logWin == nil {
		u.logWin = u.subWindow("SteamKöprü — Kayıt", fyne.NewSize(720, 420), u.logBox, nil)
	}
	u.logWin.Show()
	u.logWin.RequestFocus()
}

// ================= connections =================

func (u *ui) showConns() {
	if u.connWin == nil {
		var conns []connRow
		type connWidgets struct {
			title, detail, traffic *widget.Label
			kick, block            *widget.Button
		}
		items := map[fyne.CanvasObject]*connWidgets{}
		summary := widget.NewLabel("Aktif bağlantı yok")
		summary.Wrapping = fyne.TextWrapWord
		list := widget.NewList(
			func() int { return len(conns) },
			func() fyne.CanvasObject {
				it := &connWidgets{
					title:   bold(""),
					detail:  widget.NewLabel(""),
					traffic: widget.NewLabel(""),
					kick:    widget.NewButtonWithIcon("Kes", theme.CancelIcon(), nil),
					block:   widget.NewButtonWithIcon("Engelle", theme.ErrorIcon(), nil),
				}
				for _, l := range []*widget.Label{it.title, it.detail, it.traffic} {
					l.Truncation = fyne.TextTruncateEllipsis
				}
				it.block.Importance = widget.DangerImportance
				o := container.NewBorder(nil, nil, nil, container.NewHBox(it.kick, it.block), container.NewVBox(it.title, it.detail, it.traffic))
				items[o] = it
				return o
			},
			func(i widget.ListItemID, o fyne.CanvasObject) {
				it := items[o]
				if it == nil || i >= len(conns) {
					return
				}
				c := conns[i]
				dir := "sana bağlandı"
				if c.Outgoing {
					dir = "senin bağlantın"
				}
				it.title.SetText(fmt.Sprintf("%s — %s", c.Name, dir))
				ping := "—"
				if c.Ping >= 0 {
					ping = fmt.Sprintf("%d ms (%s)", c.Ping, quality(c.Ping))
				}
				it.detail.SetText(fmt.Sprintf("%s %d  •  Ping %s  •  %s", c.Proto, c.Port, ping, c.Route))
				it.traffic.SetText(fmt.Sprintf("Alınan %s  •  Gönderilen %s  •  %s",
					humanBytes(c.Recv), humanBytes(c.Sent), fmtDur(time.Since(c.Since))))
				h, remote, name := c.H, c.Remote, c.Name
				it.kick.OnTapped = func() { kickConn(h) }
				if c.Outgoing {
					it.block.Hide()
				} else {
					it.block.Show()
					it.block.OnTapped = func() {
						dialog.ShowConfirm("Engelle", fmt.Sprintf("%s engellensin mi? Tüm bağlantıları kesilir ve program kapanana kadar tekrar bağlanamaz (kalıcı izni de silinir).", name),
							func(ok bool) {
								if ok {
									blockPeer(remote)
									u.saveAllow()
								}
							}, u.connWin)
					}
				}
			},
		)
		list.OnSelected = func(widget.ListItemID) { list.UnselectAll() }
		u.refreshConns = func() {
			if !u.steamReady {
				return
			}
			conns = snapshotConns()
			if len(conns) == 0 {
				summary.SetText("Aktif oyun bağlantısı yok. (Oda sohbeti ve sesli konuşma burada listelenmez.)")
			} else {
				var in, out int64
				peers := map[uint64]bool{}
				for _, c := range conns {
					in += c.Recv
					out += c.Sent
					peers[c.Remote] = true
				}
				summary.SetText(fmt.Sprintf("%d bağlantı, %d kişi  •  Toplam alınan %s  •  gönderilen %s",
					len(conns), len(peers), humanBytes(in), humanBytes(out)))
			}
			list.Refresh()
		}
		u.connWin = u.subWindow("SteamKöprü — Bağlantılar", fyne.NewSize(640, 420),
			container.NewPadded(container.NewBorder(summary, nil, nil, nil, list)), nil)
	}
	u.refreshConns()
	u.connWin.Show()
	u.connWin.RequestFocus()
}

// ================= shares editor (advanced) =================

// editShares edits a list of ports in a dialog; onApply gets the result
// (empty = share no game).
func (u *ui) editShares(initial []rowSpec, onApply func([]rowSpec)) {
	type shareRow struct {
		port, name *widget.Entry
		proto      *widget.Select
	}
	var rows []*shareRow
	rowsBox := container.NewVBox()
	var rebuild func()
	rebuild = func() {
		rowsBox.Objects = nil
		for _, r := range rows {
			r := r
			del := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
				for i, x := range rows {
					if x == r {
						rows = append(rows[:i], rows[i+1:]...)
						break
					}
				}
				rebuild()
			})
			rowsBox.Add(container.NewBorder(nil, nil, nil, del, container.NewGridWithColumns(3, r.port, r.proto, r.name)))
		}
		rowsBox.Refresh()
	}
	add := func(ports, proto, name string) {
		pe := widget.NewEntry()
		pe.SetPlaceHolder("Port / aralık")
		pe.SetText(ports)
		ne := widget.NewEntry()
		ne.SetPlaceHolder("Ad (isteğe bağlı)")
		ne.SetText(name)
		ps := widget.NewSelect(protoOptions, nil)
		ps.SetSelected(share{Proto: proto}.protoLabel())
		rows = append(rows, &shareRow{pe, ne, ps})
		rebuild()
	}
	for _, r := range initial {
		add(r.Ports, r.Proto, r.Name)
	}
	if len(rows) == 0 {
		add("", protoTCP, "")
	}
	names := make([]string, len(presets))
	for i, p := range presets {
		names[i] = p.Name
	}
	var presetSel *widget.Select
	presetSel = widget.NewSelect(names, func(sel string) {
		p, ok := findPreset(sel)
		if !ok {
			return
		}
		if len(rows) == 1 && strings.TrimSpace(rows[0].port.Text) == "" {
			rows = nil
		}
		for _, r := range p.Rows {
			add(r.Ports, r.Proto, p.Name)
		}
		presetSel.ClearSelected()
	})
	presetSel.PlaceHolder = "Hazır oyun ekle..."
	addBtn := widget.NewButtonWithIcon("Port ekle", theme.ContentAddIcon(), func() { add("", protoTCP, "") })

	delGap := canvas.NewRectangle(color.Transparent)
	delGap.SetMinSize(fyne.NewSize(widget.NewButtonWithIcon("", theme.DeleteIcon(), nil).MinSize().Width, 1))
	header := container.NewBorder(nil, nil, nil, delGap,
		container.NewGridWithColumns(3, bold("Port / aralık"), bold("Protokol"), bold("Ad")))
	scroll := container.NewVScroll(rowsBox)
	scroll.SetMinSize(fyne.NewSize(0, 200))
	content := container.NewBorder(
		container.NewVBox(hint("Aralık da yazabilirsin (2456-2458) ya da virgülle birden fazla port (7777, 8888). Hiç satır bırakmazsan oyun paylaşılmaz."), header),
		container.NewGridWithColumns(2, presetSel, addBtn),
		nil, nil, scroll)
	d := dialog.NewCustomConfirm("Paylaşılan portlar", "Kaydet", "Vazgeç", content, func(ok bool) {
		if !ok {
			return
		}
		var out []rowSpec
		for _, r := range rows {
			if strings.TrimSpace(r.port.Text) == "" {
				continue
			}
			out = append(out, rowSpec{strings.TrimSpace(r.port.Text), protoFromLabel(r.proto.Selected), strings.TrimSpace(r.name.Text)})
		}
		if _, err := expandRows(out); err != nil && len(out) > 0 {
			dialog.ShowError(err, u.w)
			return
		}
		onApply(out)
	}, u.w)
	d.Resize(fyne.NewSize(600, 440))
	d.Show()
}

// ================= settings =================

func (u *ui) showSettings() {
	if u.setWin == nil {
		u.setWin = u.subWindow("SteamKöprü — Ayarlar", fyne.NewSize(640, 600), u.settingsContent(), nil)
		w := u.setWin
		w.SetCloseIntercept(func() {
			voiceTestStop() // the mic test ends with the window
			w.Hide()
		})
	}
	if u.refreshAllowed != nil {
		u.refreshAllowed()
	}
	u.setWin.Show()
	u.setWin.RequestFocus()
}

func (u *ui) settingsContent() fyne.CanvasObject {
	// ---- general ----
	trayCheck := widget.NewCheck("Kapatınca sistem tepsisine küçült", func(b bool) { u.prefs.SetBool("tray_close", b) })
	trayCheck.SetChecked(u.prefs.BoolWithFallback("tray_close", true))
	notifyCheck := widget.NewCheck("Masaüstü bildirimleri", func(b bool) {
		u.notifyOn.Store(b)
		u.prefs.SetBool("notify", b)
	})
	notifyCheck.SetChecked(u.notifyOn.Load())
	testNotify := widget.NewButtonWithIcon("Bildirimi dene", theme.InfoIcon(), func() { showToast("SteamKöprü", "Bildirimler çalışıyor") })
	check := u.updateChecker()
	autoUpdate := widget.NewCheck("Açılışta güncellemeleri denetle", func(b bool) { u.prefs.SetBool("auto_update", b) })
	autoUpdate.SetChecked(u.prefs.BoolWithFallback("auto_update", true))
	checkNow := widget.NewButtonWithIcon("Güncellemeleri denetle", theme.ViewRefreshIcon(), func() { check(true) })
	general := container.NewVScroll(container.NewVBox(
		bold("Uygulama"),
		trayCheck,
		hint("Pencere kapansa da program arka planda çalışır; paylaşım, sesli oda ve bağlantılar kopmaz."),
		notifyCheck,
		hint("Biri oyununa bağlandığında, sesli odana katıldığında/ayrıldığında, sen başka penceredeyken mesaj geldiğinde ya da katılma isteği olduğunda bildirim gösterir."),
		container.NewHBox(testNotify),
		widget.NewSeparator(),
		bold("Güncellemeler"),
		hint("Şu anki sürüm: v"+appVersion),
		autoUpdate,
		hint("Yeni sürüm GitHub'dan indirilir, doğrulanır ve sen onaylarsan kurulur."),
		container.NewHBox(checkNow),
	))

	// ---- access ----
	labels := make([]string, len(accessModes))
	for i, m := range accessModes {
		labels[i] = m.label
	}
	radio := widget.NewRadioGroup(labels, func(sel string) {
		for _, m := range accessModes {
			if m.label == sel {
				setAccessMode(m.key)
				u.prefs.SetString("access_mode", m.key)
			}
		}
	})
	radio.Required = true
	cur := u.prefs.StringWithFallback("access_mode", accessFriendsAsk)
	for _, m := range accessModes {
		if m.key == cur {
			radio.SetSelected(m.label)
		}
	}
	allowed := widget.NewLabel("")
	allowed.Wrapping = fyne.TextWrapWord
	u.refreshAllowed = func() {
		ids := allowAlwaysList()
		if len(ids) == 0 {
			allowed.SetText("Her zaman izinli kimse yok.")
			return
		}
		names := make([]string, len(ids))
		for i, id := range ids {
			if u.steamReady {
				names[i] = displayName(id)
			} else {
				names[i] = fmt.Sprint(id)
			}
		}
		allowed.SetText("Her zaman izinli: " + strings.Join(names, ", "))
	}
	clear := widget.NewButtonWithIcon("İzin listesini temizle", theme.DeleteIcon(), func() {
		setAllowAlways(nil)
		u.saveAllow()
	})
	access := container.NewVScroll(container.NewVBox(
		bold("Kimler bağlanabilir?"),
		radio,
		hint("\"Herkes bağlanabilir\" seçilirse davet bağlantını / SteamID'ni bilen herkes sesli odana ve paylaştığın oyuna bağlanabilir."),
		allowed,
		container.NewHBox(clear),
	))

	voice := container.NewVScroll(u.voiceSettings())

	// ---- about ----
	logo := canvas.NewImageFromResource(appIcon)
	logo.FillMode = canvas.ImageFillContain
	logo.SetMinSize(fyne.NewSize(96, 96))
	site, _ := url.Parse(developerURL)
	openSite := widget.NewButtonWithIcon("Web sitesini aç", theme.ComputerIcon(), func() { _ = u.a.OpenURL(site) })
	openSite.Importance = widget.HighImportance
	copyID := widget.NewButtonWithIcon("SteamID'mi kopyala", theme.ContentCopyIcon(), func() {
		if u.steamReady {
			u.a.Clipboard().SetContent(fmt.Sprint(mySteamID()))
		}
	})
	about := container.NewVScroll(container.NewVBox(
		container.NewCenter(logo),
		widget.NewLabelWithStyle("SteamKöprü", fyne.TextAlignCenter, fyne.TextStyle{Bold: true}),
		widget.NewLabelWithStyle("Steam üzerinden arkadaşlarınla oyun paylaş, yazış ve sesli konuş", fyne.TextAlignCenter, fyne.TextStyle{}),
		widget.NewLabelWithStyle("Sürüm v"+appVersion, fyne.TextAlignCenter, fyne.TextStyle{}),
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Geliştirici: "+developerName, fyne.TextAlignCenter, fyne.TextStyle{Bold: true}),
		widget.NewHyperlinkWithStyle(strings.TrimPrefix(developerURL, "https://"), site, fyne.TextAlignCenter, fyne.TextStyle{}),
		container.NewCenter(container.NewHBox(openSite, copyID)),
	))

	u.voiceSetTab = container.NewTabItemWithIcon("Ses", theme.VolumeUpIcon(), container.NewPadded(voice))
	u.setTabs = container.NewAppTabs(
		container.NewTabItemWithIcon("Genel", theme.SettingsIcon(), container.NewPadded(general)),
		container.NewTabItemWithIcon("Erişim", theme.AccountIcon(), container.NewPadded(access)),
		u.voiceSetTab,
		container.NewTabItemWithIcon("Hakkında", theme.InfoIcon(), container.NewPadded(about)),
	)
	return u.setTabs
}

// ================= updates =================

// updateChecker returns the (single) update check function.
func (u *ui) updateChecker() func(manual bool) {
	if u.checkUpdates != nil {
		return u.checkUpdates
	}
	var busy atomic.Bool
	installNow := func(info *releaseInfo) {
		bar := widget.NewProgressBar()
		label := widget.NewLabel(fmt.Sprintf("v%s indiriliyor...", info.Version))
		pd := dialog.NewCustomWithoutButtons("Güncelleniyor", container.NewVBox(label, bar), u.w)
		pd.Resize(fyne.NewSize(380, 0))
		pd.Show()
		go func() {
			defer busy.Store(false)
			start := time.Now()
			path, err := downloadUpdate(context.Background(), info, func(done, total int64) {
				mb := float64(done) / (1 << 20)
				speed := mb / max(time.Since(start).Seconds(), 0.1)
				text := fmt.Sprintf("v%s indiriliyor...  %.1f MB  •  %.1f MB/sn", info.Version, mb, speed)
				v := 0.0
				if total > 0 {
					v = float64(done) / float64(total)
					text = fmt.Sprintf("v%s indiriliyor...  %.1f / %.1f MB  •  %.1f MB/sn", info.Version, mb, float64(total)/(1<<20), speed)
				}
				fyne.Do(func() {
					bar.SetValue(v)
					label.SetText(text)
				})
			})
			if err == nil {
				err = installUpdate(path)
			}
			fyne.Do(func() {
				pd.Hide()
				if err != nil {
					logf("Güncelleme başarısız: %v", err)
					dialog.ShowError(err, u.w)
					return
				}
				logf("v%s kuruldu, yeniden başlatılıyor", info.Version)
				u.a.Quit()
			})
		}()
	}
	offer := func(info *releaseInfo, manual bool) {
		u.w.Show()
		u.w.RequestFocus()
		notes := info.Notes
		if notes == "" {
			notes = "Bu sürüm için açıklama yazılmamış."
		}
		rt := widget.NewRichTextFromMarkdown(notes)
		rt.Wrapping = fyne.TextWrapWord
		scroll := container.NewVScroll(rt)
		scroll.SetMinSize(fyne.NewSize(420, 180))
		warn := hint("Güncelleme sırasında SteamKöprü birkaç saniyeliğine kapanıp yeniden açılır; açık oda ve bağlantılar kısa süre kopar.")
		var d dialog.Dialog
		later := widget.NewButton("Sonra", func() { d.Hide(); busy.Store(false) })
		skip := widget.NewButton("Bu sürümü atla", func() {
			u.prefs.SetString("skip_version", info.Version)
			d.Hide()
			busy.Store(false)
		})
		now := widget.NewButtonWithIcon("Şimdi güncelle", theme.DownloadIcon(), func() { d.Hide(); installNow(info) })
		now.Importance = widget.HighImportance
		buttons := container.NewGridWithColumns(3, skip, later, now)
		if manual {
			buttons = container.NewGridWithColumns(2, later, now)
		}
		d = dialog.NewCustomWithoutButtons(fmt.Sprintf("Yeni sürüm: v%s (sende v%s)", info.Version, appVersion),
			container.NewBorder(nil, container.NewVBox(warn, buttons), nil, nil, scroll), u.w)
		d.Show()
	}
	u.checkUpdates = func(manual bool) {
		if !busy.CompareAndSwap(false, true) {
			return
		}
		go func() {
			info, err := checkLatest(context.Background())
			fyne.Do(func() {
				switch {
				case err != nil:
					busy.Store(false)
					logf("Güncelleme denetlenemedi: %v", err)
					if manual {
						dialog.ShowError(err, u.w)
					}
				case info == nil:
					busy.Store(false)
					if manual {
						dialog.ShowInformation("Güncel", "En son sürümü kullanıyorsun (v"+appVersion+").", u.w)
					}
				case !manual && u.prefs.String("skip_version") == info.Version:
					busy.Store(false)
				default:
					offer(info, manual)
				}
			})
		}()
	}
	return u.checkUpdates
}

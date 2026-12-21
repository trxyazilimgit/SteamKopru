package main

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	micDefault = "Windows varsayılan mikrofonu"
	micSteam   = "Steam mikrofonu (Steam'in ses ayarlarındaki)"
	outDefault = "Windows varsayılanı"
)

func (u *ui) voiceConfigFromPrefs() voiceConfig {
	c := defaultVoiceConfig()
	c.InDev = u.prefs.String("voice_in2") // v1.1.1 defaulted to Steam's mic, which often sent nothing
	c.OutDev = u.prefs.String("voice_out")
	c.MicGain = float32(u.prefs.FloatWithFallback("voice_mic_gain", 1))
	c.OutGain = float32(u.prefs.FloatWithFallback("voice_out_gain", 1))
	c.Gate = u.prefs.FloatWithFallback("voice_gate", -45)
	return c
}

// showVoiceSettings opens the settings at the voice tab.
func (u *ui) showVoiceSettings() {
	u.showSettings()
	if u.setTabs != nil && u.voiceSetTab != nil {
		u.setTabs.Select(u.voiceSetTab)
	}
}

// voiceSettings: devices, levels, test, talk mode.
func (u *ui) voiceSettings() fyne.CanvasObject {
	cfg := u.voiceConfigFromPrefs()
	apply := func(restart bool) {
		voiceSetConfig(cfg)
		if restart {
			if err := voiceRestart(); err != nil {
				dialog.ShowError(err, u.setWin)
			}
		}
		u.room.updateVoice()
	}

	// ---- devices ----
	inSel := widget.NewSelect(nil, nil)
	outSel := widget.NewSelect(nil, nil)
	fill := func() {
		ins := append([]string{micDefault, micSteam}, inputDevices()...)
		outs := append([]string{outDefault}, outputDevices()...)
		inSel.Options, outSel.Options = ins, outs
		in, out := micDefault, outDefault
		switch cfg.InDev {
		case "":
		case micSteamKey:
			in = micSteam
		default:
			in = cfg.InDev
		}
		if cfg.OutDev != "" {
			out = cfg.OutDev
		}
		inSel.Selected, outSel.Selected = in, out // no OnChanged: nothing changed
		inSel.Refresh()
		outSel.Refresh()
	}
	fill()
	gateRow := container.NewVBox()
	inSel.OnChanged = func(sel string) {
		switch sel {
		case micDefault:
			sel = ""
		case micSteam:
			sel = micSteamKey
		}
		if sel == cfg.InDev {
			return
		}
		cfg.InDev = sel
		u.prefs.SetString("voice_in2", sel)
		if sel == micSteamKey {
			gateRow.Hide()
		} else {
			gateRow.Show()
		}
		apply(true)
	}
	outSel.OnChanged = func(sel string) {
		if sel == outDefault {
			sel = ""
		}
		if sel == cfg.OutDev {
			return
		}
		cfg.OutDev = sel
		u.prefs.SetString("voice_out", sel)
		apply(true)
	}
	refreshDev := widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), fill)
	refreshDev.Importance = widget.LowImportance

	// ---- levels ----
	pct := func(v float64) string { return fmt.Sprintf("%%%d", int(v*100+0.5)) }
	micVal := widget.NewLabel(pct(float64(cfg.MicGain)))
	micGain := widget.NewSlider(0, 3)
	micGain.Step = 0.05
	micGain.SetValue(float64(cfg.MicGain))
	micGain.OnChanged = func(v float64) {
		micVal.SetText(pct(v))
		cfg.MicGain = float32(v)
		voiceSetConfig(cfg)
	}
	micGain.OnChangeEnded = func(v float64) { u.prefs.SetFloat("voice_mic_gain", v) }

	outVal := widget.NewLabel(pct(float64(cfg.OutGain)))
	outGain := widget.NewSlider(0, 2)
	outGain.Step = 0.05
	outGain.SetValue(float64(cfg.OutGain))
	outGain.OnChanged = func(v float64) {
		outVal.SetText(pct(v))
		cfg.OutGain = float32(v)
		voiceSetConfig(cfg)
	}
	outGain.OnChangeEnded = func(v float64) { u.prefs.SetFloat("voice_out_gain", v) }

	gateVal := widget.NewLabel("")
	gateText := func(v float64) string { return fmt.Sprintf("%.0f dB", v) }
	gateVal.SetText(gateText(cfg.Gate))
	gate := widget.NewSlider(-70, -20)
	gate.Step = 1
	gate.SetValue(cfg.Gate)
	gate.OnChanged = func(v float64) {
		gateVal.SetText(gateText(v))
		cfg.Gate = v
		voiceSetConfig(cfg)
	}
	gate.OnChangeEnded = func(v float64) { u.prefs.SetFloat("voice_gate", v) }
	gateRow.Objects = []fyne.CanvasObject{
		widget.NewLabel("Ses algılama eşiği: bunun altındaki sesler gönderilmez. Sesin kesik kesik gidiyorsa sola, arka plan sesi gidiyorsa sağa çek."),
		container.NewBorder(nil, nil, widget.NewLabel("Hassas"), container.NewHBox(widget.NewLabel("Az hassas"), gateVal), gate),
	}
	if cfg.InDev == micSteamKey {
		gateRow.Hide()
	}

	// ---- test ----
	meter := newLevelMeter()
	state := widget.NewLabel("")
	state.Wrapping = fyne.TextWrapWord
	var testBtn *widget.Button
	running := false
	setIdle := func() {
		testBtn.SetText("Mikrofonu test et")
		testBtn.SetIcon(theme.MediaPlayIcon())
		testBtn.Importance = widget.HighImportance
		testBtn.Refresh()
	}
	testBtn = widget.NewButtonWithIcon("Mikrofonu test et", theme.MediaPlayIcon(), func() {
		if voiceTesting() {
			voiceTestStop()
			setIdle()
			return
		}
		if err := voiceTestStart(); err != nil {
			dialog.ShowError(err, u.setWin)
			return
		}
		testBtn.SetText("Testi durdur")
		testBtn.SetIcon(theme.MediaStopIcon())
		testBtn.Importance = widget.DangerImportance
		testBtn.Refresh()
	})
	testBtn.Importance = widget.HighImportance
	go func() { // the meter: live while testing or in a voice room
		t := time.NewTicker(80 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			fyne.Do(func() {
				testing, active := voiceTesting(), voiceActive()
				if !testing && running && testBtn.Text != "Mikrofonu test et" {
					setIdle() // stopped elsewhere (window closed, joined voice)
				}
				running = testing
				if !testing && !active {
					meter.set(0, false)
					txt := "Teste başlayınca konuş: çubuk hareket etmeli ve kendi sesini duymalısın."
					if state.Text != txt {
						state.SetText(txt)
					}
					return
				}
				lvl, sending := micLevel()
				meter.set(meterValue(lvl), sending)
				txt := ""
				switch {
				case lvl <= -90:
					txt = "Ses çok düşük ya da gelmiyor: konuşmayı dene. Konuşurken de çubuk dolmuyorsa mikrofon seçimini, Windows mikrofon izinlerini ve (Steam mikrofonunda) Steam > Ayarlar > Sesli'yi kontrol et."
				case !sending:
					txt = fmt.Sprintf("Seviye %.0f dB: gönderilmiyor (eşiğin altında ya da bas-konuş tuşu basılı değil).", lvl)
				default:
					txt = fmt.Sprintf("Seviye %.0f dB: sesin iletiliyor.", lvl)
				}
				if testing {
					txt += " Kendi sesini duyuyorsun."
				}
				if state.Text != txt {
					state.SetText(txt)
				}
			})
		}
	}()

	// ---- talk mode ----
	keyLabels := make([]string, len(pttKeys))
	for i, k := range pttKeys {
		keyLabels[i] = k.Label
	}
	keySel := widget.NewSelect(keyLabels, func(sel string) {
		for _, k := range pttKeys {
			if k.Label == sel {
				u.prefs.SetInt("voice_ptt_key", k.VK)
				voiceSetPTT(u.prefs.BoolWithFallback("voice_ptt", false), k.VK)
				u.room.updateVoice()
			}
		}
	})
	keySel.SetSelected(pttLabel(u.prefs.IntWithFallback("voice_ptt_key", 0x05)))
	modeRadio := widget.NewRadioGroup([]string{"Ses algılama (konuşunca otomatik)", "Bas-konuş"}, func(sel string) {
		ptt := sel == "Bas-konuş"
		u.prefs.SetBool("voice_ptt", ptt)
		voiceSetPTT(ptt, u.prefs.IntWithFallback("voice_ptt_key", 0x05))
		if ptt {
			keySel.Enable()
		} else {
			keySel.Disable()
		}
		u.room.updateVoice()
	})
	modeRadio.Required = true
	modeRadio.Horizontal = true
	if u.prefs.BoolWithFallback("voice_ptt", false) {
		modeRadio.SetSelected("Bas-konuş")
	} else {
		modeRadio.SetSelected("Ses algılama (konuşunca otomatik)")
	}

	form := widget.NewForm(
		widget.NewFormItem("Mikrofon", container.NewBorder(nil, nil, nil, refreshDev, inSel)),
		widget.NewFormItem("Hoparlör", outSel),
		widget.NewFormItem("Mikrofon seviyesi", container.NewBorder(nil, nil, nil, micVal, micGain)),
		widget.NewFormItem("Hoparlör sesi", container.NewBorder(nil, nil, nil, outVal, outGain)),
	)
	return container.NewVBox(
		bold("Cihazlar"),
		form,
		hint("Önerilen: Windows mikrofonu (varsayılan ya da listeden biri). Steam mikrofonu bazı hesaplarda hiç ses göndermez; onda mikrofon seviyesi ve eşik uygulanmaz."),
		gateRow,
		widget.NewSeparator(),
		bold("Test"),
		container.NewBorder(nil, nil, testBtn, nil, vcenter(meter)),
		state,
		widget.NewSeparator(),
		bold("Konuşma şekli"),
		modeRadio,
		container.NewBorder(nil, nil, widget.NewLabel("Bas-konuş tuşu:"), nil, keySel),
		hint("Tuş oyun içindeyken de çalışır. Fare yan tuşları oyunlarda en az çakışan seçenektir."),
		widget.NewSeparator(),
		bold("Kişilerin ses seviyesi"),
		hint("Sesli odada ya da sunucu listesinde bir kişinin yanındaki hoparlör simgesine bas: herkesin sesini ayrı ayrı (%0–%200) ayarlarsın, ayar hatırlanır."),
	)
}

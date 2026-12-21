package main

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

//go:embed assets/icon.png
var iconPNG []byte

var appIcon = fyne.NewStaticResource("icon.png", iconPNG)

const (
	developerName = "Yusuf Özbaş"
	developerURL  = "https://trxyazilim.com"
)

var protoOptions = []string{"TCP", "UDP", "TCP+UDP"}

func protoFromLabel(l string) string {
	switch l {
	case "UDP":
		return protoUDP
	case "TCP+UDP":
		return protoBoth
	}
	return protoTCP
}

func stateText(f friend) string {
	var parts []string
	if f.sharing {
		g := "Oyun paylaşıyor"
		if f.game != "" {
			g += ": " + f.game
		}
		parts = append(parts, g)
	}
	if f.roomOpen {
		v := "Sesli oda açık"
		if f.roomCount > 1 {
			v += fmt.Sprintf(" (%d kişi)", f.roomCount)
		}
		parts = append(parts, v)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " • ")
	}
	if f.inApp {
		return "SteamKöprü açık"
	}
	switch f.state {
	case 0:
		return "Çevrimdışı"
	case 2:
		return "Meşgul"
	case 3, 4:
		return "Uzakta"
	}
	return "Çevrimiçi"
}

func fmtDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d sn", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d dk", int(d.Minutes()))
	}
	return fmt.Sprintf("%d sa %d dk", int(d.Hours()), int(d.Minutes())%60)
}

var accessModes = []struct{ key, label string }{
	{accessFriendsAsk, "Arkadaşlar otomatik, diğerleri için sor (önerilen)"},
	{accessFriends, "Sadece Steam arkadaşlarım bağlanabilir"},
	{accessAsk, "Herkes için bana sor"},
	{accessAll, "Herkes bağlanabilir"},
}

func bold(s string) *widget.Label {
	return widget.NewLabelWithStyle(s, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}

// hint is a smaller explanatory text (readable in the dark theme too).
func hint(s string) *widget.Label {
	l := widget.NewLabel(s)
	l.Wrapping = fyne.TextWrapWord
	l.SizeName = theme.SizeNameCaptionText
	return l
}

func main() {
	justUpdated := afterUpdate()
	inv := inviteFromArgs(os.Args[1:])
	if forwardToRunning(inv) {
		return // the running copy shows itself (and handles the invite)
	}
	u := newUI()
	u.pending = inv
	if justUpdated {
		logf("SteamKöprü v%s sürümüne güncellendi", appVersion)
	}
	u.run()
}

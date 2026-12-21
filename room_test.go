package main

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseInvite(t *testing.T) {
	const id = uint64(76561198000000001)
	ok := []string{
		"steamkopru://katil/76561198000000001",
		"steamkopru://oyun/76561198000000001",
		"steamkopru://katil/76561198000000001/", // Windows may add a slash
		"  76561198000000001 ",
		"https://steamcommunity.com/profiles/76561198000000001/",
		"[U:1:39734273]",
	}
	for _, s := range ok {
		got, err := parseInvite(s)
		if err != nil || got != id {
			t.Errorf("parseInvite(%q) = %d, %v; want %d", s, got, err, id)
		}
	}
	for _, s := range []string{"", "merhaba", "12345", "https://steamcommunity.com/id/birisi", "99999999999999999"} {
		if _, err := parseInvite(s); err == nil {
			t.Errorf("parseInvite(%q) should fail", s)
		}
	}
	if got := inviteFromArgs([]string{"-x", "steamkopru://oda/76561198000000001/"}); got != (invite{inviteVoice, id}) {
		t.Errorf("voice invite from args: %+v", got)
	}
	if got := inviteFromArgs([]string{"STEAMKOPRU://oyun/76561198000000001"}); got != (invite{inviteGame, id}) {
		t.Errorf("game invite from args: %+v", got)
	}
	if got := inviteFromArgs([]string{"76561198000000001"}); got.ID != 0 {
		t.Error("a bare number on the command line is not an invite")
	}
	for _, k := range []string{inviteGame, inviteVoice} {
		if got, _ := parseInvite(inviteLink(k, id)); got != id || linkKind(inviteLink(k, id)) != k {
			t.Errorf("inviteLink(%s) does not round-trip", k)
		}
	}
}

func TestDetectGames(t *testing.T) {
	ports := []listenPort{
		{Port: 53124, Proto: protoTCP, Exe: "javaw.exe"}, // Minecraft LAN world
		{Port: 2456, Proto: protoUDP, Exe: "valheim.exe"},
		{Port: 8080, Proto: protoTCP, Exe: "node.exe"}, // NoDetect preset
		{Port: 135, Proto: protoTCP, Exe: "svchost.exe"},
	}
	got := detectGames(ports)
	var names []string
	for _, g := range got {
		names = append(names, g.Name)
	}
	if !reflect.DeepEqual(names, []string{"Minecraft Java", "Valheim"}) {
		t.Fatalf("detected %v", names)
	}
	if got[0].Rows[0].Ports != "53124" || got[0].Rows[0].Proto != protoTCP {
		t.Errorf("minecraft rows %+v", got[0].Rows)
	}
	if !strings.Contains(got[0].Why, "LAN") {
		t.Errorf("why = %q", got[0].Why)
	}
	// Satisfactory needs both of its rows
	if g := detectGames([]listenPort{{Port: 7777, Proto: protoUDP}}); len(g) != 0 {
		t.Errorf("partial match detected: %+v", g)
	}
}

func TestMixFrame(t *testing.T) {
	const n = frameSamples
	full := func(k int, v int16) []int16 {
		p := make([]int16, k)
		for i := range p {
			p[i] = v
		}
		return p
	}
	pre := mixRate * prebufferMs / 1000
	frame := make([]int16, n)
	a := &speaker{pcm: full(pre+n, 30000)}
	b := &speaker{pcm: full(100, 100)} // not enough buffered yet
	sp := map[uint64]*speaker{1: a, 2: b}
	mixFrame(frame, sp, map[uint64]float32{}, false, 1)
	if frame[0] != 0 || frame[n-1] != 30000 || len(a.pcm) != pre || len(b.pcm) != 100 {
		t.Fatalf("fade-in / prebuffer: first %d last %d, a %d, b %d", frame[0], frame[n-1], len(a.pcm), len(b.pcm))
	}
	b.pcm = full(pre+n, 30000)
	mixFrame(frame, sp, map[uint64]float32{}, false, 1)
	if frame[n-1] != 32767 { // clipped, not wrapped around
		t.Errorf("not clamped: %v", frame[n-1])
	}
	mixFrame(frame, sp, map[uint64]float32{1: 0, 2: 0.5}, false, 1)
	if frame[n-1] != 15000 {
		t.Errorf("volume: %v", frame[n-1])
	}
	mixFrame(frame, sp, nil, true, 1)
	if frame[n-1] != 0 {
		t.Errorf("deaf should be silent: %v", frame[n-1])
	}

	// running dry fades out instead of cutting off
	c := &speaker{pcm: full(pre+n/2, 20000), started: true, fade: 1}
	sp = map[uint64]*speaker{3: c}
	for len(c.pcm) >= n {
		mixFrame(frame, sp, nil, false, 1)
	}
	left := len(c.pcm)
	mixFrame(frame, sp, nil, false, 1)
	if c.started || left == 0 || frame[0] != 20000 || frame[left] != 0 {
		t.Errorf("dry: started %v left %d first %d after %d", c.started, left, frame[0], frame[left])
	}
	if frame[left-1] > 1000 {
		t.Errorf("no fade-out at the end: %d", frame[left-1])
	}

	// too much buffered: plays faster to catch up
	d := &speaker{pcm: full(mixRate*catchUpMs/1000+5*n, 1000), started: true, fade: 1}
	before := len(d.pcm)
	mixFrame(frame, map[uint64]*speaker{4: d}, nil, false, 1)
	if before-len(d.pcm) <= n {
		t.Errorf("no catch-up: consumed %d", before-len(d.pcm))
	}
}

func TestULaw(t *testing.T) {
	for _, v := range []int16{0, 1, -1, 100, -100, 1000, -1000, 8000, -8000, 32767, -32768} {
		got := ulawDecode(ulawEncode(v))
		d := int(got) - int(v)
		if d < 0 {
			d = -d
		}
		lim := int(v) / 16
		if lim < 0 {
			lim = -lim
		}
		if d > lim+8 && !(v == -32768 && got == -32124) && !(v == 32767 && got == 32124) {
			t.Errorf("%d -> %d", v, got)
		}
	}
}

func TestAppendCapped(t *testing.T) {
	buf := appendCapped([]int16{1, 2, 3}, []int16{4, 5}, 4)
	if !reflect.DeepEqual(buf, []int16{2, 3, 4, 5}) {
		t.Errorf("got %v", buf)
	}
}

func TestCleanText(t *testing.T) {
	if got := cleanText("  selam\r\ndünya\x00\x07 ", 100); got != "selam  dünya" {
		t.Errorf("got %q", got)
	}
	if got := cleanText(strings.Repeat("ş", 600), maxChatLen); len([]rune(got)) != maxChatLen {
		t.Errorf("not capped: %d", len([]rune(got)))
	}
}

func TestSanitizeShares(t *testing.T) {
	in := []share{{Port: 0}, {Port: 70000}, {Port: 25565, Proto: "garip", Name: "Mine\ncraft"}, {Port: 19132, Proto: protoUDP}}
	got := sanitizeShares(in)
	want := []share{{Port: 25565, Proto: protoTCP, Name: "Mine craft"}, {Port: 19132, Proto: protoUDP}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// The room messages must survive JSON and old clients must still parse the
// fields they know (op/shares).
func TestRoomMessageJSON(t *testing.T) {
	m := ctlMsg{Op: "welcome", V: protoVersion, Title: "Minecraft",
		History: []chatLine{{From: 76561198000000001, Name: "Ali", Text: "selam", TS: time.Now().Unix(), Seq: 9}}}
	b := ctlBytes(m)
	if b[0] != tagCtl {
		t.Fatal("tag")
	}
	var back ctlMsg
	if err := json.Unmarshal(b[1:], &back); err != nil {
		t.Fatal(err)
	}
	if back.Title != "Minecraft" || len(back.History) != 1 || back.History[0].From != 76561198000000001 {
		t.Errorf("got %+v", back)
	}
	if back.History[0].Seq != 0 {
		t.Error("local sequence numbers must not go on the wire")
	}
	v := voicePacket(76561198000000001, []byte{1, 2, 3})
	if v[0] != tagVoice || len(v) != 12 {
		t.Errorf("voice packet %v", v)
	}
}

func TestADPCMRoundTrip(t *testing.T) {
	pcm := make([]int16, frameSamples)
	for i := range pcm {
		pcm[i] = int16(8000 * math.Sin(float64(i)*2*math.Pi*440/mixRate))
	}
	var st adpcmState
	a := adpcmEncode(pcm, &st)
	b := adpcmEncode(pcm, &st) // second packet continues the state
	for _, pkt := range [][]byte{a, b} {
		out := adpcmDecode(pkt)
		if len(out) != len(pcm) {
			t.Fatalf("decoded %d samples, want %d", len(out), len(pcm))
		}
		var errSum, sigSum float64
		for i := range pcm {
			d := float64(out[i]) - float64(pcm[i])
			errSum += d * d
			sigSum += float64(pcm[i]) * float64(pcm[i])
		}
		if snr := 10 * math.Log10(sigSum/errSum); snr < 15 {
			t.Fatalf("SNR %.1f dB too low", snr)
		}
	}
	if adpcmDecode([]byte{1, 2}) != nil || adpcmDecode([]byte{0, 0, 99, 0}) != nil {
		t.Fatal("malformed packets must be rejected")
	}
}

func TestLevelDB(t *testing.T) {
	if levelDB(make([]int16, 100)) != -100 {
		t.Fatal("silence")
	}
	full := make([]int16, 100)
	for i := range full {
		full[i] = 32767
	}
	if l := levelDB(full); l < -0.1 || l > 0.1 {
		t.Fatalf("full scale = %.2f dB", l)
	}
}

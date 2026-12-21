package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Every SteamKopru is a "server" addressed by its SteamID. Connecting to a
// friend joins their server over one Steam P2P connection (vport 0, see
// tunnel.go): you get the ports they share and see whether their voice room
// is open. The voice room is a part of the server that its owner opens and
// closes; people connected to the server may enter it.
//
//   member -> host  {"op":"join","name":...}
//   host -> member  {"op":"pending"}                    the owner is asked to approve
//   host -> member  {"op":"welcome",...}                name, shares, voice room, people, chat so far
//   host -> all     {"op":"state",...}                  shares / voice room / people changed
//   member -> host  {"op":"vjoin"} / {"op":"vleave"}    enter / leave the voice room
//   host -> member  {"op":"vclosed"}                    voice room closed (still connected)
//   member -> host  {"op":"vstate","muted":..}
//   both ways       {"op":"chat",...}                   server text chat, open to everyone
//                                                       connected, voice or not (host relays)
//   member -> host  tagVoice + codec byte + audio
//   host -> member  tagVoice + speaker SteamID (8 bytes LE) + codec byte + audio
//
// A v1.0 host doesn't know "join"; then the member falls back to the old
// one-shot share list query (ports only, no people, no voice).

const (
	tagVoice = 2

	protoVersion = 3
	maxChatLen   = 500
	chatKeep     = 100
	maxVoicePkt  = 8 << 10
	joinTimeout  = 25 * time.Second // to reach the host
	legacyWait   = 8 * time.Second  // connected but no answer at all: a v1.0 host
	approvalWait = 90 * time.Second // the owner may be asked first
)

type roomMember struct {
	ID    uint64 `json:"id"`
	Name  string `json:"name"`
	Host  bool   `json:"host,omitempty"`
	Voice bool   `json:"voice,omitempty"` // in the voice room
	Muted bool   `json:"muted,omitempty"`
}

type chatLine struct {
	From   uint64 `json:"from,omitempty"`
	Name   string `json:"name,omitempty"`
	Text   string `json:"text"`
	TS     int64  `json:"ts"`
	System bool   `json:"sys,omitempty"`
	Seq    int64  `json:"-"` // local order, lets the UI skip lines it already shows
}

// roomEvent tells the UI something changed.
type roomEvent struct {
	Kind   int
	Line   chatLine
	Where  int // evChat: chatMine or chatThere
	Reason string
}

// which server's chat a line belongs to
const (
	chatMine  = iota // my server
	chatThere        // the server I'm connected to
)

const (
	evUpdate      = iota
	evChat        // a server chat line
	evClosed      // my connection to a server ended
	evVoiceClosed // the voice room I was in closed (I stay connected)
)

// my connection to someone else's server
const (
	sessNone = iota
	sessJoining
	sessMember
	sessLegacy // v1.0 host: ports only
)

// which voice room I'm in
const (
	voiceNowhere = iota
	voiceMine
	voiceThere
)

var (
	room struct {
		// my server
		voiceOpen bool
		chat      []chatLine // my server's chat
		sChat     []chatLine // the chat of the server I'm connected to
		seq       int64

		// my connection to a server
		state     int
		h         uint32
		host      uint64
		hostName  string
		up        bool
		replied   bool
		hostVoice bool
		members   []roomMember
		shares    []share
		maps      []mapping
		mapErr    string
		leaving   bool
		reason    string
		gen       int

		// me in voice
		voiceAt int
		myMuted bool
	}

	// roomFn is called with mu held; it must not block.
	roomFn = func(roomEvent) {}
)

// ---------- helpers ----------

func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if n >= max {
			break
		}
		if r == '\n' || r == '\r' || r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func sanitizeShares(in []share) []share {
	var out []share
	for _, s := range in {
		if s.Port > 0 && s.Port <= 65535 {
			if s.Proto != protoUDP && s.Proto != protoBoth {
				s.Proto = protoTCP
			}
			s.Name = cleanText(s.Name, 60)
			out = append(out, s)
		}
		if len(out) >= 256 {
			break
		}
	}
	return out
}

func sameShares(a, b []share) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func lastLines(l []chatLine, n int) []chatLine {
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return append([]chatLine(nil), l...)
}

// must hold mu
func appendChat(where int, line chatLine) {
	room.seq++
	line.Seq = room.seq
	log := &room.chat
	if where == chatThere {
		log = &room.sChat
	}
	*log = append(*log, line)
	if len(*log) > chatKeep {
		*log = (*log)[len(*log)-chatKeep:]
	}
	roomFn(roomEvent{Kind: evChat, Where: where, Line: line})
}

// serverChat returns my server's chat.
func serverChat() []chatLine {
	mu.Lock()
	defer mu.Unlock()
	return append([]chatLine(nil), room.chat...)
}

func systemLine(text string) chatLine {
	return chatLine{Text: text, TS: time.Now().Unix(), System: true}
}

func voicePacket(speaker uint64, data []byte) []byte {
	pkt := make([]byte, 9+len(data))
	pkt[0] = tagVoice
	binary.LittleEndian.PutUint64(pkt[1:9], speaker)
	copy(pkt[9:], data)
	return pkt
}

// ---------- snapshots for the UI ----------

// peerInfo is one person on my server (or on the server I'm connected to).
type peerInfo struct {
	ID      uint64
	Name    string
	Friend  bool
	Voice   bool
	Muted   bool
	Host    bool
	Me      bool
	Ping    int32 // -1 unknown
	Route   string
	Direct  bool
	HasLink bool // I have a connection to them (ping/route are meaningful)
	Since   time.Time
	Legacy  bool // v1.0 client: game connections only
}

// must hold mu
func linkStats(h uint32) (ping int32, route string, direct bool) {
	ping = -1
	if rt, ok := getRT(h); ok {
		ping = rt.ping
	}
	if ci, ok := getInfo(h); ok && ci.state == stateConnected {
		if pop := popName(ci.popRelay); pop != "" {
			route = "Steam rölesi (" + strings.ToUpper(pop) + ")"
		} else {
			route, direct = "Doğrudan P2P", true
		}
	}
	return
}

// serverPeers lists who is connected to my server, with link quality.
func serverPeers() []peerInfo {
	mu.Lock()
	defer mu.Unlock()
	var out []peerInfo
	seen := map[uint64]bool{}
	for _, c := range memberConns() {
		p := peerInfo{ID: c.remote, Name: c.member.Name, Friend: isFriend(c.remote), Voice: c.member.Voice,
			Muted: c.member.Muted, Since: c.since, HasLink: true}
		p.Ping, p.Route, p.Direct = linkStats(c.h)
		out = append(out, p)
		seen[c.remote] = true
	}
	// v1.0 clients have no session, only game connections
	add := func(remote uint64, h uint32, since time.Time) {
		if seen[remote] {
			return
		}
		seen[remote] = true
		p := peerInfo{ID: remote, Name: displayName(remote), Friend: isFriend(remote), Since: since, Legacy: true, HasLink: true}
		p.Ping, p.Route, p.Direct = linkStats(h)
		out = append(out, p)
	}
	for _, t := range tunnels {
		if t.isUp && !t.outgoing {
			add(t.remote, t.h, t.since)
		}
	}
	for _, c := range ctrlConns {
		if c.udp != nil {
			add(c.remote, c.h, c.since)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Since.Before(out[b].Since) })
	return out
}

// sessionView is my connection to someone else's server.
type sessionView struct {
	State     int
	Host      uint64
	HostName  string
	HostVoice bool
	Shares    []share
	Maps      []mapping
	MapErr    string
	People    []peerInfo // the host first (with my link to it), then the others
	Chat      []chatLine
}

func sessionSnapshot() sessionView {
	mu.Lock()
	defer mu.Unlock()
	v := sessionView{State: room.state, Host: room.host, HostName: room.hostName, HostVoice: room.hostVoice,
		Shares: append([]share(nil), room.shares...), Maps: append([]mapping(nil), room.maps...), MapErr: room.mapErr,
		Chat: append([]chatLine(nil), room.sChat...)}
	if room.state == sessNone {
		return v
	}
	hp := peerInfo{ID: room.host, Name: room.hostName, Host: true, Friend: isFriend(room.host), Ping: -1}
	if room.h != 0 && room.up {
		hp.HasLink = true
		hp.Ping, hp.Route, hp.Direct = linkStats(room.h)
	}
	for _, m := range room.members {
		if m.Host {
			hp.Voice, hp.Muted = m.Voice, m.Muted
		}
	}
	v.People = append(v.People, hp)
	for _, m := range room.members {
		if !m.Host {
			v.People = append(v.People, peerInfo{ID: m.ID, Name: m.Name, Me: m.ID == selfID, Friend: isFriend(m.ID),
				Voice: m.Voice, Muted: m.Muted, Ping: -1})
		}
	}
	return v
}

// voiceView is the voice room I'm in.
type voiceView struct {
	At       int
	HostID   uint64
	HostName string
	Members  []roomMember // people in the voice room
	Chat     []chatLine
	MyOpen   bool // my own voice room is open
}

func voiceSnapshot() voiceView {
	mu.Lock()
	defer mu.Unlock()
	v := voiceView{At: room.voiceAt, MyOpen: room.voiceOpen}
	switch room.voiceAt {
	case voiceMine:
		v.Chat = append([]chatLine(nil), room.chat...)
	case voiceThere:
		v.Chat = append([]chatLine(nil), room.sChat...)
	}
	switch room.voiceAt {
	case voiceMine:
		v.HostID, v.HostName = selfID, myName()
		v.Members = myVoiceMembers()
	case voiceThere:
		v.HostID, v.HostName = room.host, room.hostName
		for _, m := range room.members {
			if m.Voice {
				v.Members = append(v.Members, m)
			}
		}
	}
	return v
}

// ---------- my server ----------

// must hold mu
func memberConns() []*ctrlConn {
	var out []*ctrlConn
	for _, c := range ctrlConns {
		if c.member != nil {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].since.Before(out[b].since) })
	return out
}

// must hold mu: everyone on my server, me first.
func serverMembers() []roomMember {
	out := []roomMember{{ID: selfID, Name: myName(), Host: true, Voice: room.voiceAt == voiceMine, Muted: room.myMuted}}
	for _, c := range memberConns() {
		out = append(out, *c.member)
	}
	return out
}

// must hold mu
func myVoiceMembers() []roomMember {
	var out []roomMember
	for _, m := range serverMembers() {
		if m.Voice {
			out = append(out, m)
		}
	}
	return out
}

// must hold mu
func hostBroadcast(m ctlMsg, voiceOnly bool) {
	b := ctlBytes(m)
	for _, c := range memberConns() {
		if !voiceOnly || c.member.Voice {
			sendMsg(c.h, b)
		}
	}
}

// must hold mu: tell everyone the server's state, update presence and UI.
func serverChanged() {
	hostBroadcast(ctlMsg{Op: "state", Shares: hostShares, Voice: room.voiceOpen, Members: serverMembers()}, false)
	if room.voiceOpen {
		setRichPresence(rpRoom, "1")
		setRichPresence(rpCount, strconv.Itoa(len(myVoiceMembers())))
	} else {
		setRichPresence(rpRoom, "")
		setRichPresence(rpCount, "")
	}
	roomFn(roomEvent{Kind: evUpdate})
}

// openVoiceRoom opens my voice room and puts me in it.
func openVoiceRoom() error {
	mu.Lock()
	defer mu.Unlock()
	if room.voiceOpen {
		return nil
	}
	if room.voiceAt == voiceThere {
		return fmt.Errorf("önce bulunduğun sesli odadan ayrıl")
	}
	room.voiceOpen = true
	room.voiceAt = voiceMine
	hostAddChat(systemLine(myName() + " sesli sohbet odasını açtı"))
	logf("Sesli oda acildi")
	serverChanged()
	return nil
}

// closeVoiceRoom closes my voice room; people stay connected to my server.
func closeVoiceRoom() {
	mu.Lock()
	defer mu.Unlock()
	if !room.voiceOpen {
		return
	}
	for _, c := range memberConns() {
		if c.member.Voice {
			sendMsg(c.h, ctlBytes(ctlMsg{Op: "vclosed"}))
			c.member.Voice, c.member.Muted = false, false
		}
	}
	room.voiceOpen = false
	if room.voiceAt == voiceMine {
		room.voiceAt = voiceNowhere
	}
	hostAddChat(systemLine(myName() + " sesli sohbet odasını kapattı"))
	logf("Sesli oda kapatildi")
	serverChanged()
	roomFn(roomEvent{Kind: evVoiceClosed, Reason: "Sesli odanı kapattın"})
}

// must hold mu
func hostAddChat(line chatLine) {
	hostBroadcast(ctlMsg{Op: "chat", Chat: &line}, false)
	appendChat(chatMine, line)
}

// must hold mu; poll thread. Session requests from someone with access.
func hostRoomOp(c *ctrlConn, m ctlMsg) {
	switch m.Op {
	case "join":
		if c.member != nil {
			return
		}
		for h2, c2 := range ctrlConns { // one session per person
			if c2 != c && c2.member != nil && c2.remote == c.remote {
				c2.member = nil
				closeReqs = append(closeReqs, h2)
			}
		}
		name := friendName(c.remote)
		if name == "" || name == "[unknown]" {
			name = cleanText(m.Name, 32)
		}
		if name == "" {
			name = displayName(c.remote)
		}
		c.member = &roomMember{ID: c.remote, Name: name}
		c.since = time.Now()
		sendMsg(c.h, ctlBytes(ctlMsg{Op: "welcome", V: protoVersion, Name: myName(), Shares: hostShares,
			Voice: room.voiceOpen, Members: serverMembers(), History: lastLines(room.chat, 50)}))
		hostAddChat(systemLine(name + " sunucuya bağlandı"))
		logf("%s sunucuna baglandi", name)
		notifyFn("Sunucuna bağlandı", name+" sunucuna bağlandı")
		serverChanged()
	case "vjoin":
		if c.member == nil || c.member.Voice {
			return
		}
		if !room.voiceOpen {
			sendMsg(c.h, ctlBytes(ctlMsg{Op: "vclosed"}))
			return
		}
		c.member.Voice, c.member.Muted = true, m.Muted
		hostAddChat(systemLine(c.member.Name + " sesli odaya katıldı"))
		serverChanged()
	case "vleave":
		if c.member == nil || !c.member.Voice {
			return
		}
		c.member.Voice, c.member.Muted = false, false
		hostAddChat(systemLine(c.member.Name + " sesli odadan ayrıldı"))
		serverChanged()
	case "vstate":
		if c.member == nil || !c.member.Voice {
			return
		}
		c.member.Muted = m.Muted
		serverChanged()
	case "chat":
		if c.member == nil || m.Chat == nil {
			return
		}
		now := time.Now()
		if now.Sub(c.chatWindow) > 5*time.Second {
			c.chatWindow, c.chatCount = now, 0
		}
		if c.chatCount++; c.chatCount > 8 { // flood guard
			return
		}
		if text := cleanText(m.Chat.Text, maxChatLen); text != "" {
			hostAddChat(chatLine{From: c.remote, Name: c.member.Name, Text: text, TS: now.Unix()})
		}
	case "leave":
		closeReqs = append(closeReqs, c.h)
	}
}

// must hold mu; poll thread. Voice from a member: relay to the others in voice.
func hostVoice(c *ctrlConn, data []byte) {
	if c.member == nil || !c.member.Voice || c.member.Muted || len(data) < 2 || len(data) > maxVoicePkt {
		return
	}
	pkt := voicePacket(c.remote, data)
	for _, o := range memberConns() {
		if o != c && o.member.Voice {
			sendMsgFlags(o.h, pkt, sendUnreliableNoNagle)
		}
	}
	if room.voiceAt == voiceMine {
		voiceIncoming(c.remote, data)
	}
}

// must hold mu; a member's session closed (called from closeTunnel).
func hostMemberGone(c *ctrlConn) {
	name, wasVoice := c.member.Name, c.member.Voice
	c.member = nil
	logf("%s sunucundan ayrildi", name)
	if wasVoice {
		hostAddChat(systemLine(name + " sesli odadan ayrıldı"))
	}
	hostAddChat(systemLine(name + " sunucudan ayrıldı"))
	serverChanged()
}

// kickPeer drops someone from my server: session, voice and game connections.
func kickPeer(id uint64) {
	mu.Lock()
	defer mu.Unlock()
	for h, c := range ctrlConns {
		if c.remote == id {
			if c.member != nil {
				sendMsg(h, ctlBytes(ctlMsg{Err: "sunucudan atıldın"}))
			}
			closeReqs = append(closeReqs, h)
		}
	}
	for h, t := range tunnels {
		if t.remote == id && !t.outgoing {
			closeReqs = append(closeReqs, h)
		}
	}
	logf("%s sunucudan atildi", displayName(id))
}

// ---------- my connection to a server ----------

// joinServer connects to a friend's server. Progress arrives through roomFn.
func joinServer(target uint64) error {
	mu.Lock()
	defer mu.Unlock()
	if room.state != sessNone {
		if room.host == target {
			return nil
		}
		return fmt.Errorf("önce %s sunucusundan ayrıl", room.hostName)
	}
	if target == selfID {
		return fmt.Errorf("kendi sunucuna bağlanamazsın")
	}
	h := connectP2P(target, 0)
	if h == 0 {
		return fmt.Errorf("Steam bağlantısı başlatılamadı")
	}
	room.gen++
	gen := room.gen
	room.state = sessJoining
	room.h, room.host, room.up, room.replied = h, target, false, false
	requestUserInfo(target)
	room.hostName = displayName(target)
	room.hostVoice, room.members, room.shares, room.maps, room.mapErr = false, nil, nil, nil, ""
	room.leaving, room.reason = false, ""
	logf("%s sunucusuna baglaniliyor...", room.hostName)
	roomFn(roomEvent{Kind: evUpdate})
	go func() {
		time.Sleep(joinTimeout)
		mu.Lock()
		if room.gen == gen && room.state == sessJoining && !room.up {
			room.reason = "arkadaşına ulaşılamadı. SteamKöprü'sünün açık olduğundan emin ol"
			closeReqs = append(closeReqs, h)
			mu.Unlock()
			return
		}
		mu.Unlock()
		time.Sleep(approvalWait)
		mu.Lock()
		if room.gen == gen && room.state == sessJoining {
			room.reason = "arkadaşın bağlantı isteğine cevap vermedi"
			closeReqs = append(closeReqs, h)
		}
		mu.Unlock()
	}()
	return nil
}

// leaveServer disconnects from the server (and its voice room).
func leaveServer() {
	mu.Lock()
	defer mu.Unlock()
	switch room.state {
	case sessNone:
		return
	case sessLegacy:
		host := room.host
		resetSession("Bağlantıyı kestin")
		go stopClient(host)
		return
	}
	room.leaving = true
	if room.up {
		sendMsg(room.h, ctlBytes(ctlMsg{Op: "leave"}))
	}
	closeReqs = append(closeReqs, room.h)
}

// must hold mu; poll thread: the connection to the host is up.
func memberConnected() {
	room.up = true
	sendMsg(room.h, ctlBytes(ctlMsg{Op: "join", Name: myName(), V: protoVersion}))
	roomFn(roomEvent{Kind: evUpdate})
	gen, h := room.gen, room.h
	go func() { // a v1.0 host never answers "join"
		time.Sleep(legacyWait)
		mu.Lock()
		if room.gen != gen || room.state != sessJoining || room.replied {
			mu.Unlock()
			return
		}
		host := room.host
		room.gen++ // closing the old connection must not end the session
		room.state = sessLegacy
		room.h, room.up = 0, false
		closeReqs = append(closeReqs, h)
		logf("Arkadasin eski surum kullaniyor: sadece port paylasimi")
		roomFn(roomEvent{Kind: evUpdate})
		gen := room.gen
		mu.Unlock()
		shares, err := queryHost(host)
		var maps []mapping
		if err == nil {
			maps, err = startClient(host, shares)
		}
		mu.Lock()
		defer mu.Unlock()
		if room.gen != gen || room.state != sessLegacy {
			return
		}
		if err != nil {
			resetSession("Arkadaşına bağlanılamadı: " + err.Error())
			return
		}
		room.shares, room.maps = shares, maps
		roomFn(roomEvent{Kind: evUpdate})
	}()
}

// must hold mu; poll thread: one message from the host.
func memberMsg(b []byte) {
	if len(b) == 0 {
		return
	}
	if b[0] == tagVoice {
		if len(b) > 10 && room.voiceAt == voiceThere {
			voiceIncoming(binary.LittleEndian.Uint64(b[1:9]), b[9:])
		}
		return
	}
	var m ctlMsg
	if b[0] != tagCtl || json.Unmarshal(b[1:], &m) != nil {
		return
	}
	room.replied = true
	setMembers := func() {
		room.members = nil
		for _, x := range m.Members {
			x.Name = cleanText(x.Name, 32)
			room.members = append(room.members, x)
		}
	}
	setShares := func(force bool) {
		s := sanitizeShares(m.Shares)
		if force || !sameShares(s, room.shares) {
			room.shares, room.maps, room.mapErr = s, nil, ""
			go memberMapShares(room.gen, room.host, s)
		}
	}
	switch {
	case m.Err != "":
		room.reason = m.Err
		closeReqs = append(closeReqs, room.h)
	case m.Op == "pending":
		logf("Arkadasinin onayi bekleniyor")
	case m.Op == "welcome":
		room.state = sessMember
		if n := cleanText(m.Name, 32); n != "" && friendName(room.host) == "" {
			room.hostName = n
		}
		room.hostVoice = m.Voice
		setMembers()
		setShares(true)
		room.sChat = nil
		for _, l := range m.History {
			l.Text, l.Name = cleanText(l.Text, maxChatLen), cleanText(l.Name, 32)
			room.seq++
			l.Seq = room.seq
			room.sChat = append(room.sChat, l)
		}
		logf("%s sunucusuna baglandin", room.hostName)
		roomFn(roomEvent{Kind: evUpdate})
	case m.Op == "state" && room.state == sessMember:
		room.hostVoice = m.Voice
		setMembers()
		setShares(false)
		if !m.Voice && room.voiceAt == voiceThere {
			voiceClosedThere()
		}
		roomFn(roomEvent{Kind: evUpdate})
	case m.Op == "vclosed":
		if room.voiceAt == voiceThere {
			voiceClosedThere()
		}
	case m.Op == "chat" && m.Chat != nil && room.state == sessMember:
		l := *m.Chat
		l.Text, l.Name = cleanText(l.Text, maxChatLen), cleanText(l.Name, 32)
		if l.Text != "" {
			appendChat(chatThere, l)
		}
	}
}

// must hold mu
func voiceClosedThere() {
	room.voiceAt = voiceNowhere
	roomFn(roomEvent{Kind: evVoiceClosed, Reason: room.hostName + " sesli sohbet odasını kapattı"})
}

// memberMapShares opens local ports for the host's shares.
func memberMapShares(gen int, host uint64, shares []share) {
	var maps []mapping
	var err error
	if len(shares) > 0 {
		maps, err = startClient(host, shares)
	} else {
		stopClient(0)
	}
	mu.Lock()
	defer mu.Unlock()
	if room.gen != gen || room.state != sessMember || !sameShares(shares, room.shares) {
		return
	}
	room.maps, room.mapErr = maps, ""
	if err != nil {
		room.mapErr = err.Error()
	}
	roomFn(roomEvent{Kind: evUpdate})
}

// must hold mu
func resetSession(msg string) {
	if room.voiceAt == voiceThere {
		room.voiceAt = voiceNowhere
	}
	room.sChat = nil
	room.gen++
	room.state = sessNone
	room.h, room.host, room.up, room.replied = 0, 0, false, false
	room.hostVoice, room.members, room.shares, room.maps, room.mapErr = false, nil, nil, nil, ""
	logf("%s", msg)
	roomFn(roomEvent{Kind: evClosed, Reason: msg})
}

// must hold mu; poll thread: the connection to the host is gone.
func memberGone(reason string) {
	closeConn(room.h, false)
	host := room.host
	msg := room.reason
	switch {
	case room.leaving:
		msg = "Bağlantıyı kestin"
	case msg != "":
		msg = "Bağlantı kapandı: " + msg
	case room.state == sessMember:
		msg = "Sunucu bağlantısı koptu"
		if reason != "" {
			msg += ": " + reason
		}
	default:
		msg = "Arkadaşına bağlanılamadı"
		if reason != "" {
			msg += ": " + reason
		}
	}
	resetSession(msg)
	go stopClient(host)
}

// ---------- the voice room, both sides ----------

// enterVoice puts me into the voice room of the server I'm connected to.
func enterVoice() error {
	mu.Lock()
	defer mu.Unlock()
	switch {
	case room.state != sessMember:
		return fmt.Errorf("önce arkadaşının sunucusuna bağlan")
	case !room.hostVoice:
		return fmt.Errorf("%s adlı arkadaşının sesli sohbet odası açık değil", room.hostName)
	case room.voiceAt == voiceMine:
		return fmt.Errorf("önce kendi sesli odanı kapat")
	case room.voiceAt == voiceThere:
		return nil
	}
	room.voiceAt = voiceThere
	sendMsg(room.h, ctlBytes(ctlMsg{Op: "vjoin", Muted: room.myMuted}))
	roomFn(roomEvent{Kind: evUpdate})
	return nil
}

// exitVoice leaves the voice room I'm in (closing it if it is mine).
func exitVoice() {
	mu.Lock()
	at := room.voiceAt
	if at == voiceThere {
		room.voiceAt = voiceNowhere
		if room.up {
			sendMsg(room.h, ctlBytes(ctlMsg{Op: "vleave"}))
		}
		roomFn(roomEvent{Kind: evVoiceClosed, Reason: "Sesli odadan ayrıldın"})
	}
	mu.Unlock()
	if at == voiceMine {
		closeVoiceRoom()
	}
}

// sendChat posts a message to my server's chat or to the chat of the
// server I'm connected to. Voice is not needed for either.
func sendChat(where int, text string) {
	text = cleanText(text, maxChatLen)
	if text == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	switch {
	case where == chatMine:
		hostAddChat(chatLine{From: selfID, Name: myName(), Text: text, TS: time.Now().Unix()})
	case room.state == sessMember && room.up:
		sendMsg(room.h, ctlBytes(ctlMsg{Op: "chat", Chat: &chatLine{Text: text}}))
	}
}

// setMyVoiceState publishes whether my mic is muted.
func setMyVoiceState(_, muted bool) {
	mu.Lock()
	defer mu.Unlock()
	room.myMuted = muted
	switch room.voiceAt {
	case voiceMine:
		serverChanged()
	case voiceThere:
		sendMsg(room.h, ctlBytes(ctlMsg{Op: "vstate", Muted: muted}))
	}
}

// sendMyVoice sends captured voice (codec byte + audio) to the room.
func sendMyVoice(data []byte) {
	mu.Lock()
	defer mu.Unlock()
	if room.myMuted {
		return
	}
	switch room.voiceAt {
	case voiceMine:
		pkt := voicePacket(selfID, data)
		for _, c := range memberConns() {
			if c.member.Voice {
				sendMsgFlags(c.h, pkt, sendUnreliableNoNagle)
			}
		}
	case voiceThere:
		if room.up {
			pkt := make([]byte, 1+len(data))
			pkt[0] = tagVoice
			copy(pkt[1:], data)
			sendMsgFlags(room.h, pkt, sendUnreliableNoNagle)
		}
	}
}

// myServerMembers lists everyone on my server (me first).
func myServerMembers() []roomMember {
	mu.Lock()
	defer mu.Unlock()
	return serverMembers()
}

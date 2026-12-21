package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Direct invites: if the friend runs SteamKopru, the invite travels over
// Steam P2P (control channel, vport 0) and pops up on their screen with a
// "Katıl" button, so nobody has to paste links into a chat.
//
//   inviter -> friend  {"op":"invite","kind":"oda"|"oyun","name":...,"title":...}
//   friend -> inviter  {"ok":true} or {"err":...}
//
// Only Steam friends (or people on the permanent allow list) may invite;
// it never needs the access approval prompt, as it opens nothing by itself.

const (
	inviteTimeout = 15 * time.Second
	inviteMinGap  = 5 * time.Second // per sender, against spam
)

type inviteReq struct {
	kind, title string
	up, fin     bool
	done        chan error
}

func (r *inviteReq) finish(err error) {
	if !r.fin {
		r.fin = true
		r.done <- err // buffered 1
	}
}

var (
	invites    = map[uint32]*inviteReq{}
	lastInvite = map[uint64]time.Time{}

	// inviteFn shows a received invite (called with mu held; must not block).
	inviteFn = func(from uint64, name, kind, title string) {}
)

var errInviteUnreachable = errors.New("davet ulaşmadı: arkadaşının SteamKöprü'sü kapalı ya da eski sürüm olabilir")

// sendInvite delivers an invite to a friend's running SteamKopru.
func sendInvite(to uint64, kind, title string) error {
	mu.Lock()
	h := connectP2P(to, 0)
	if h == 0 {
		mu.Unlock()
		return errors.New("Steam bağlantısı başlatılamadı")
	}
	req := &inviteReq{kind: kind, title: title, done: make(chan error, 1)}
	invites[h] = req
	mu.Unlock()
	select {
	case err := <-req.done:
		return err
	case <-time.After(inviteTimeout):
		requestClose(h)
		return errInviteUnreachable
	}
}

// must hold mu; poll thread: the invite connection is up, send the invite.
func inviteConnected(h uint32, req *inviteReq) {
	req.up = true
	sendMsg(h, ctlBytes(ctlMsg{Op: "invite", Kind: req.kind, Title: req.title, Name: myName()}))
}

// must hold mu; poll thread: read the friend's answer.
func pollInvite(h uint32, req *inviteReq) {
	n := recvMsgs(h, 4, func(b []byte) {
		var m ctlMsg
		if len(b) == 0 || b[0] != tagCtl || json.Unmarshal(b[1:], &m) != nil {
			return
		}
		switch {
		case m.OK:
			req.finish(nil)
		case m.Err != "":
			req.finish(fmt.Errorf("davet gönderilemedi: %s", m.Err))
		default:
			return
		}
		closeReqs = append(closeReqs, h)
	})
	if n < 0 {
		closeReqs = append(closeReqs, h)
	}
}

// must hold mu; the invite connection closed (from closeTunnel).
func inviteGone(h uint32, req *inviteReq) {
	delete(invites, h)
	closeConn(h, false)
	req.finish(errInviteUnreachable)
}

// must hold mu; poll thread: someone sent me an invite.
func hostInvite(c *ctrlConn, m ctlMsg) {
	reply := func(err string) {
		if err == "" {
			sendMsg(c.h, ctlBytes(ctlMsg{OK: true}))
		} else {
			sendMsg(c.h, ctlBytes(ctlMsg{Err: err}))
		}
	}
	switch {
	case sessionDeny[c.remote]:
		reply("engellendin")
		closeReqs = append(closeReqs, c.h)
		return
	case !isFriend(c.remote) && !allowAlways[c.remote]:
		reply("sadece Steam arkadaşları davet gönderebilir")
		closeReqs = append(closeReqs, c.h)
		return
	case m.Kind != inviteGame && m.Kind != inviteVoice:
		reply("geçersiz davet")
		return
	case time.Since(lastInvite[c.remote]) < inviteMinGap:
		reply("çok sık davet gönderiliyor, biraz bekle")
		return
	}
	lastInvite[c.remote] = time.Now()
	reply("")
	name := displayName(c.remote)
	logf("%s seni davet etti (%s)", name, m.Kind)
	inviteFn(c.remote, name, m.Kind, cleanText(m.Title, 60))
}

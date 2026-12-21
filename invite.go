package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// Invite links, the protocol handler that
// makes them open SteamKopru, and the single-instance hand-off: a second copy
// (e.g. started by clicking a link) passes its request to the running one and
// exits, so Steam is never initialised twice.

const (
	linkScheme = "steamkopru"
	ipcHello   = "SKOPRU2"

	inviteGame  = "oyun" // steamkopru://oyun/<SteamID64>: connect to their shared game
	inviteVoice = "oda"  // steamkopru://oda/<SteamID64>: join their voice room
)

type invite struct {
	Kind string
	ID   uint64
}

func inviteLink(kind string, id uint64) string {
	return linkScheme + "://" + kind + "/" + strconv.FormatUint(id, 10)
}

// linkKind reads the kind from a steamkopru:// link ("" if not one).
func linkKind(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if !strings.HasPrefix(s, linkScheme+":") {
		return ""
	}
	rest := strings.TrimLeft(strings.TrimPrefix(s, linkScheme+":"), "/")
	if strings.HasPrefix(rest, inviteVoice+"/") || strings.HasPrefix(rest, "katil/") {
		return inviteVoice
	}
	return inviteGame
}

// validSteamID64: public universe, individual account.
func validSteamID64(id uint64) bool {
	return id>>56 == 1 && (id>>52)&0xF == 1 && id&0xFFFFFFFF != 0
}

var (
	reDigits   = regexp.MustCompile(`\d{17}`)
	reSteamID3 = regexp.MustCompile(`\[U:1:(\d+)\]`)
)

// parseInvite understands an invite link, a SteamID64, a steamcommunity
// profile link (/profiles/<id>) or a SteamID3 ([U:1:123]).
func parseInvite(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("davet bağlantısı ya da SteamID gir")
	}
	if m := reSteamID3.FindStringSubmatch(s); m != nil {
		if acc, err := strconv.ParseUint(m[1], 10, 32); err == nil && acc != 0 {
			return 76561197960265728 + acc, nil
		}
	}
	if m := reDigits.FindString(s); m != "" {
		if id, err := strconv.ParseUint(m, 10, 64); err == nil && validSteamID64(id) {
			return id, nil
		}
	}
	if strings.Contains(s, "steamcommunity.com/id/") {
		return 0, fmt.Errorf("özel profil adresleri çözülemiyor. Arkadaşından SteamKöprü'deki davet bağlantısını ya da SteamID'sini iste")
	}
	return 0, fmt.Errorf("bu bir davet bağlantısı ya da SteamID değil")
}

// inviteFromArgs finds an invite in the command line (protocol handler).
func inviteFromArgs(args []string) invite {
	for _, a := range args {
		if k := linkKind(a); k != "" {
			if id, err := parseInvite(a); err == nil {
				return invite{k, id}
			}
		}
	}
	return invite{}
}

// registerLinkHandler makes steamkopru:// links open this exe (per user, no
// admin rights). Re-run at every start so a moved exe keeps working.
func registerLinkHandler() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	base := `Software\Classes\` + linkScheme
	set := func(path, name, val string) error {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE|registry.QUERY_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		if cur, _, err := k.GetStringValue(name); err == nil && cur == val {
			return nil
		}
		return k.SetStringValue(name, val)
	}
	for _, e := range []struct{ path, name, val string }{
		{base, "", "URL:SteamKöprü"},
		{base, "URL Protocol", ""},
		{base + `\DefaultIcon`, "", `"` + exe + `",0`},
		{base + `\shell\open\command`, "", `"` + exe + `" "%1"`},
	} {
		if err := set(e.path, e.name, e.val); err != nil {
			return err
		}
	}
	return nil
}

// ---------- single instance ----------

func instanceFile() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "SteamKopru", "instance.port")
}

// forwardToRunning hands the request to an already running SteamKopru.
// Returns true if one answered (this process should then exit).
func forwardToRunning(inv invite) bool {
	f := instanceFile()
	b, err := os.ReadFile(f)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || port <= 0 || port > 65535 {
		return false
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	kind := inv.Kind
	if kind == "" {
		kind = "-"
	}
	fmt.Fprintf(c, "%s %s %d\n", ipcHello, kind, inv.ID)
	reply, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && strings.TrimSpace(reply) == "OK"
}

// listenInstance serves later copies; onRequest gets the invite (ID 0 = just
// show the window). Call it once the window exists.
func listenInstance(onRequest func(inv invite)) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	f := instanceFile()
	os.MkdirAll(filepath.Dir(f), 0755)
	os.WriteFile(f, []byte(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)), 0644)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(2 * time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				fields := strings.Fields(line)
				if len(fields) != 3 || fields[0] != ipcHello {
					return
				}
				inv := invite{Kind: fields[1]}
				inv.ID, _ = strconv.ParseUint(fields[2], 10, 64)
				if inv.Kind != inviteGame && inv.Kind != inviteVoice || !validSteamID64(inv.ID) {
					inv = invite{}
				}
				fmt.Fprintln(c, "OK")
				onRequest(inv)
			}()
		}
	}()
}

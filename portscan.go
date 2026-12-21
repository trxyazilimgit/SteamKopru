package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

// Finds game servers running on this PC from the system's listening TCP
// ports and bound UDP ports (iphlpapi), so the user doesn't have to know any
// port numbers. Minecraft Java "Open to LAN" picks a new port every time; we
// spot it as a TCP port owned by java(w).exe.

type listenPort struct {
	Port  int
	Proto string // protoTCP or protoUDP
	PID   uint32
	Exe   string // lower-case file name, "" if unknown
}

const (
	afInet               = 2
	afInet6              = 23
	tcpTableOwnerPIDList = 3 // TCP_TABLE_OWNER_PID_LISTENER
	udpTableOwnerPID     = 1 // UDP_TABLE_OWNER_PID
	errInsufficientBuf   = 122
)

var (
	iphlpapi             = syscall.NewLazyDLL("iphlpapi.dll")
	procExtTCP           = iphlpapi.NewProc("GetExtendedTcpTable")
	procExtUDP           = iphlpapi.NewProc("GetExtendedUdpTable")
	procOpenProcess      = kernel32.NewProc("OpenProcess")
	procQueryImageName   = kernel32.NewProc("QueryFullProcessImageNameW")
	processQueryLimitedI = uintptr(0x1000)
)

// extTable calls GetExtended{Tcp,Udp}Table with a growing buffer.
func extTable(proc *syscall.LazyProc, af, class uintptr) []byte {
	size := uint32(16 << 10)
	for i := 0; i < 4; i++ {
		buf := make([]byte, size)
		r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, af, class, 0)
		if r == 0 {
			return buf
		}
		if r != errInsufficientBuf {
			return nil
		}
		size += 4 << 10
	}
	return nil
}

func le32(b []byte, o int) uint32 {
	return uint32(b[o]) | uint32(b[o+1])<<8 | uint32(b[o+2])<<16 | uint32(b[o+3])<<24
}

// rows walks a MIB_*TABLE_OWNER_PID: entry count, then fixed-size rows.
func rows(buf []byte, rowSize, portOff, pidOff int, proto string, out []listenPort) []listenPort {
	if len(buf) < 4 {
		return out
	}
	n := int(le32(buf, 0))
	for i := 0; i < n; i++ {
		o := 4 + i*rowSize
		if o+rowSize > len(buf) {
			break
		}
		p := le32(buf, o+portOff)
		port := int(uint16(p>>8&0xFF) | uint16(p&0xFF)<<8) // network byte order
		out = append(out, listenPort{Port: port, Proto: proto, PID: le32(buf, o+pidOff)})
	}
	return out
}

func processName(pid uint32, cache map[uint32]string) string {
	if n, ok := cache[pid]; ok {
		return n
	}
	name := ""
	if h, _, _ := procOpenProcess.Call(processQueryLimitedI, 0, uintptr(pid)); h != 0 {
		var buf [520]uint16
		size := uint32(len(buf))
		if r, _, _ := procQueryImageName.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			name = strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:size])))
		}
		syscall.CloseHandle(syscall.Handle(h))
	}
	cache[pid] = name
	return name
}

// listeningPorts lists TCP listeners and bound UDP ports (IPv4 and IPv6),
// leaving out SteamKopru's own (the local ends of joined rooms).
func listeningPorts() []listenPort {
	var all []listenPort
	all = rows(extTable(procExtTCP, afInet, tcpTableOwnerPIDList), 24, 8, 20, protoTCP, all)
	all = rows(extTable(procExtTCP, afInet6, tcpTableOwnerPIDList), 56, 20, 52, protoTCP, all)
	all = rows(extTable(procExtUDP, afInet, udpTableOwnerPID), 12, 4, 8, protoUDP, all)
	all = rows(extTable(procExtUDP, afInet6, udpTableOwnerPID), 28, 20, 24, protoUDP, all)
	self := uint32(os.Getpid())
	cache := map[uint32]string{}
	seen := map[string]bool{}
	var out []listenPort
	for _, l := range all {
		k := fmt.Sprint(l.Proto, l.Port)
		if l.PID == self || l.Port == 0 || seen[k] {
			continue
		}
		seen[k] = true
		l.Exe = processName(l.PID, cache)
		out = append(out, l)
	}
	return out
}

// detectedGame = a preset whose server seems to be running, with the rows
// to share (the port may differ from the preset, e.g. Minecraft LAN).
type detectedGame struct {
	Name string
	Rows []presetRow
	Why  string
}

func javaExe(exe string) bool { return exe == "java.exe" || exe == "javaw.exe" }

// detectGames matches listening ports against the game presets.
func detectGames(ports []listenPort) []detectedGame {
	tcp, udp := map[int]listenPort{}, map[int]listenPort{}
	for _, l := range ports {
		if l.Proto == protoTCP {
			tcp[l.Port] = l
		} else {
			udp[l.Port] = l
		}
	}
	has := func(r presetRow) bool {
		ps, err := parsePortSpec(r.Ports)
		if err != nil {
			return false
		}
		p := ps[0]
		switch r.Proto {
		case protoUDP:
			_, ok := udp[p]
			return ok
		case protoBoth:
			_, a := tcp[p]
			_, b := udp[p]
			return a || b
		}
		_, ok := tcp[p]
		return ok
	}
	var out []detectedGame
	for _, p := range presets {
		if p.Name == "Minecraft Java" || p.NoDetect {
			continue // found by process below
		}
		all := len(p.Rows) > 0
		for _, r := range p.Rows {
			all = all && has(r)
		}
		if all {
			first, _ := parsePortSpec(p.Rows[0].Ports)
			out = append(out, detectedGame{Name: p.Name, Rows: p.Rows, Why: fmt.Sprintf("port %d açık", first[0])})
		}
	}
	// Minecraft Java: any TCP listener of a Java process (server or LAN world)
	var javaPorts []int
	for port, l := range tcp {
		if javaExe(l.Exe) {
			javaPorts = append(javaPorts, port)
		}
	}
	sort.Ints(javaPorts)
	var java []detectedGame
	for _, port := range javaPorts {
		why := "Minecraft sunucusu"
		if port != 25565 {
			why = "LAN'a açılmış dünya"
		}
		java = append(java, detectedGame{Name: "Minecraft Java", Rows: []presetRow{{fmt.Sprint(port), protoTCP}},
			Why: fmt.Sprintf("%s, port %d", why, port)})
	}
	return append(java, out...)
}

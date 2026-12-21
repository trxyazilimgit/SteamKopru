package main

import (
	"fmt"
	"strconv"
	"strings"
)

// presetRow = one row a preset fills into the share table.
type presetRow struct {
	Ports string // "25565", "2456-2458" or "7777,8888"
	Proto string
}

type preset struct {
	Name     string
	Rows     []presetRow
	Note     string
	NoDetect bool // too common a port to guess the game from
}

var presets = []preset{
	{Name: "Minecraft Java", Rows: []presetRow{{"25565", protoTCP}}, Note: "Dünyayı LAN'a açtıysan port her seferinde değişir. SteamKöprü çalışan dünyayı kendisi bulur; bulamazsa sohbette yazan portu gir."},
	{Name: "Minecraft Bedrock", Rows: []presetRow{{"19132", protoUDP}}},
	{Name: "Terraria", Rows: []presetRow{{"7777", protoTCP}}},
	{Name: "Valheim", Rows: []presetRow{{"2456-2458", protoUDP}}},
	{Name: "Factorio", Rows: []presetRow{{"34197", protoUDP}}},
	{Name: "Stardew Valley", Rows: []presetRow{{"24642", protoUDP}}},
	{Name: "Project Zomboid", Rows: []presetRow{{"16261-16262", protoUDP}}},
	{Name: "Palworld", Rows: []presetRow{{"8211", protoUDP}}},
	{Name: "Don't Starve Together", Rows: []presetRow{{"10999", protoUDP}}},
	{Name: "Satisfactory", Rows: []presetRow{{"7777", protoBoth}, {"8888", protoTCP}}},
	{Name: "7 Days to Die", Rows: []presetRow{{"26900", protoTCP}, {"26900-26902", protoUDP}}},
	{Name: "Rust", Rows: []presetRow{{"28015", protoUDP}}},
	{Name: "Web sunucusu (8080)", Rows: []presetRow{{"8080", protoTCP}}, NoDetect: true},
}

func findPreset(name string) (preset, bool) {
	for _, p := range presets {
		if p.Name == name {
			return p, true
		}
	}
	return preset{}, false
}

const maxPortsPerRow = 100

// parsePortSpec turns "25565", "2456-2458" or "7777, 8888" into port numbers.
func parsePortSpec(spec string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil || a <= 0 || a > 65535 {
			return nil, fmt.Errorf("geçersiz port: %q", part)
		}
		b := a
		if isRange {
			b, err = strconv.Atoi(strings.TrimSpace(hi))
			if err != nil || b < a || b > 65535 {
				return nil, fmt.Errorf("geçersiz port aralığı: %q", part)
			}
		}
		if len(out)+(b-a+1) > maxPortsPerRow {
			return nil, fmt.Errorf("bir satırda en fazla %d port olabilir: %q", maxPortsPerRow, spec)
		}
		for p := a; p <= b; p++ {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("port boş")
	}
	return out, nil
}

// rowSpec = one row of the host table as typed by the user (persisted as-is).
type rowSpec struct {
	Ports, Proto, Name string
}

// rows are stored as "25565/tcp=Minecraft;2456-2458/udp=Valheim"
// (older "25565=Minecraft" entries are read as TCP).
func parseRowSpecs(s string) []rowSpec {
	var out []rowSpec
	for _, part := range strings.Split(s, ";") {
		ports, name, _ := strings.Cut(part, "=")
		ports, proto, _ := strings.Cut(ports, "/")
		if _, err := parsePortSpec(ports); err != nil {
			continue
		}
		if proto != protoUDP && proto != protoBoth {
			proto = protoTCP
		}
		out = append(out, rowSpec{strings.TrimSpace(ports), proto, strings.TrimSpace(name)})
	}
	return out
}

func formatRowSpecs(rs []rowSpec) string {
	clean := strings.NewReplacer(";", " ", "=", " ", "/", " ")
	parts := make([]string, len(rs))
	for i, r := range rs {
		parts[i] = fmt.Sprintf("%s/%s=%s", strings.ReplaceAll(r.Ports, " ", ""), r.Proto, clean.Replace(r.Name))
	}
	return strings.Join(parts, ";")
}

// expandRows turns table rows into individual shares; the same port given
// twice with different protocols becomes TCP+UDP.
func expandRows(rs []rowSpec) ([]share, error) {
	var out []share
	seen := map[int]int{}
	for _, r := range rs {
		if strings.TrimSpace(r.Ports) == "" {
			continue
		}
		ports, err := parsePortSpec(r.Ports)
		if err != nil {
			return nil, err
		}
		for _, p := range ports {
			if i, ok := seen[p]; ok {
				if out[i].Proto != r.Proto {
					out[i].Proto = protoBoth
				}
				continue
			}
			seen[p] = len(out)
			out = append(out, share{Port: p, Proto: r.Proto, Name: r.Name})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("en az bir port girmelisin")
	}
	if len(out) > 256 {
		return nil, fmt.Errorf("en fazla 256 port paylaşılabilir")
	}
	return out, nil
}

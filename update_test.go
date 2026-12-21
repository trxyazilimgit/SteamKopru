package main

import (
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.1", "1.0.0", 1},
		{"1.0.0", "v1.0.0", 0},
		{"1.2.10", "1.2.9", 1},
		{"1.2", "1.2.0", 0},
		{"0.9.9", "1.0.0", -1},
		{"v2.0.0-beta", "1.9.0", 1},
		{"1.0.0", "1.0.0+build5", 0},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPickRelease(t *testing.T) {
	rel := func(tag string, names ...string) ghRelease {
		r := ghRelease{TagName: tag, Body: "notlar"}
		for _, n := range names {
			r.Assets = append(r.Assets, struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
				Size int64  `json:"size"`
			}{n, "https://example.invalid/" + n, 1000})
		}
		return r
	}
	if info, err := pickRelease(rel("v1.0.0", updateAssetName, updateHashName), "1.0.0"); info != nil || err != nil {
		t.Fatalf("same version offered: %v %v", info, err)
	}
	info, err := pickRelease(rel("v1.1.0", updateAssetName, updateHashName), "1.0.0")
	if err != nil || info == nil || info.Version != "1.1.0" || info.exeURL == "" || info.hashURL == "" {
		t.Fatalf("newer release not offered: %+v %v", info, err)
	}
	if _, err := pickRelease(rel("v1.1.0", updateAssetName), "1.0.0"); err == nil {
		t.Fatal("release without checksum must be refused")
	}
	pre := rel("v9.0.0", updateAssetName, updateHashName)
	pre.Prerelease = true
	if info, _ := pickRelease(pre, "1.0.0"); info != nil {
		t.Fatal("prerelease offered")
	}
}

func TestParseHashFile(t *testing.T) {
	h := strings.Repeat("ab", 32)
	for _, in := range []string{h, h + "  SteamKopru.exe\n", strings.ToUpper(h) + " *SteamKopru.exe"} {
		if b, err := parseHashFile([]byte(in)); err != nil || len(b) != 32 {
			t.Errorf("parseHashFile(%q) failed: %v", in, err)
		}
	}
	for _, in := range []string{"", "zz", "abcd  SteamKopru.exe"} {
		if _, err := parseHashFile([]byte(in)); err == nil {
			t.Errorf("parseHashFile(%q) accepted bad input", in)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// appVersion is the running version. Bump it before every release and tag the
// GitHub release with the same number (e.g. v1.1.0). build.sh can override it
// with -ldflags "-X main.appVersion=...".
var appVersion = "1.1.1"

const (
	updateRepo      = "trxyazilimgit/SteamKopru"
	updateAssetName = "SteamKopru.exe"
	updateHashName  = "SteamKopru.exe.sha256"
	updateMaxSize   = 200 << 20 // refuse absurdly large downloads
)

type releaseInfo struct {
	Version string // without the leading "v"
	Notes   string
	PageURL string
	exeURL  string
	exeSize int64
	hashURL string
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	Body       string `json:"body"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

var errNotFound = errors.New("GitHub'da bulunamadı")

var updateHTTP = &http.Client{Timeout: 10 * time.Minute}

func ghGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SteamKopru-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub'a ulaşılamadı: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errNotFound
		}
		return nil, fmt.Errorf("GitHub yanıtı: %s", resp.Status)
	}
	return resp, nil
}

// checkLatest returns the latest release if it is newer than the running one,
// or nil when already up to date.
func checkLatest(ctx context.Context) (*releaseInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := ghGet(ctx, "https://api.github.com/repos/"+updateRepo+"/releases/latest")
	if errors.Is(err, errNotFound) {
		return nil, nil // no release published yet
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("sürüm bilgisi okunamadı: %w", err)
	}
	return pickRelease(r, appVersion)
}

// pickRelease turns a GitHub release into an update offer (nil = nothing newer).
func pickRelease(r ghRelease, current string) (*releaseInfo, error) {
	if r.Draft || r.Prerelease || compareVersions(r.TagName, current) <= 0 {
		return nil, nil
	}
	info := &releaseInfo{Version: strings.TrimPrefix(strings.TrimSpace(r.TagName), "v"), Notes: strings.TrimSpace(r.Body), PageURL: r.HTMLURL}
	for _, a := range r.Assets {
		switch a.Name {
		case updateAssetName:
			info.exeURL, info.exeSize = a.URL, a.Size
		case updateHashName:
			info.hashURL = a.URL
		}
	}
	if info.exeURL == "" || info.hashURL == "" {
		return nil, fmt.Errorf("v%s yayında ama %s / %s dosyaları eksik", info.Version, updateAssetName, updateHashName)
	}
	if info.exeSize > updateMaxSize {
		return nil, fmt.Errorf("güncelleme dosyası beklenmedik derecede büyük")
	}
	return info, nil
}

// compareVersions compares dotted numeric versions ("v1.2.10" > "1.2.9").
// Anything after a '-' or '+' is ignored; missing parts count as 0.
func compareVersions(a, b string) int {
	norm := func(s string) []int {
		s = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(s)), "v")
		if i := strings.IndexAny(s, "-+ "); i >= 0 {
			s = s[:i]
		}
		var out []int
		for _, p := range strings.Split(s, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				n = 0
			}
			out = append(out, n)
		}
		return out
	}
	x, y := norm(a), norm(b)
	for len(x) < len(y) {
		x = append(x, 0)
	}
	for len(y) < len(x) {
		y = append(y, 0)
	}
	for i := range x {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// parseHashFile accepts "<hex>" or sha256sum output "<hex>  SteamKopru.exe".
func parseHashFile(b []byte) ([]byte, error) {
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return nil, errors.New("doğrulama dosyası boş")
	}
	h, err := hex.DecodeString(strings.ToLower(f[0]))
	if err != nil || len(h) != sha256.Size {
		return nil, errors.New("doğrulama dosyası geçersiz")
	}
	return h, nil
}

// downloadUpdate fetches the new exe next to the running one, verifies its
// SHA-256 and returns the path of the verified file.
func downloadUpdate(ctx context.Context, info *releaseInfo, progress func(done, total int64)) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}

	resp, err := ghGet(ctx, info.hashURL)
	if err != nil {
		return "", err
	}
	hb, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	want, err := parseHashFile(hb)
	if err != nil {
		return "", err
	}

	resp, err = ghGet(ctx, info.exeURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	total := resp.ContentLength
	if total <= 0 {
		total = info.exeSize
	}
	newPath := exe + ".new"
	f, err := os.Create(newPath)
	if err != nil {
		return "", fmt.Errorf("dosya yazılamadı (klasöre yazma iznin olmayabilir): %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(newPath)
		}
	}()
	h := sha256.New()
	var done int64
	buf := make([]byte, 64<<10)
	src := io.LimitReader(resp.Body, updateMaxSize+1)
	head := make([]byte, 0, 2)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if len(head) < 2 {
				head = append(head, buf[:min(n, 2-len(head))]...)
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return "", err
			}
			h.Write(buf[:n])
			done += int64(n)
			if done > updateMaxSize {
				return "", errors.New("güncelleme dosyası beklenmedik derecede büyük")
			}
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("indirme yarıda kesildi: %w", rerr)
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if !bytes.Equal(h.Sum(nil), want) {
		return "", errors.New("indirilen dosya doğrulanamadı (SHA-256 uyuşmuyor), güncelleme iptal edildi")
	}
	if string(head) != "MZ" {
		return "", errors.New("indirilen dosya bir Windows programı değil, güncelleme iptal edildi")
	}
	ok = true
	return newPath, nil
}

// installUpdate swaps the verified file in place of the running exe (Windows
// allows renaming a running exe) and starts the new version, which waits for
// this process to exit before touching Steam. The caller must then quit.
func installUpdate(newPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("eski sürüm kenara alınamadı: %w", err)
	}
	if err := os.Rename(newPath, exe); err != nil {
		os.Rename(old, exe) // roll back
		return fmt.Errorf("yeni sürüm yerleştirilemedi: %w", err)
	}
	cmd := exec.Command(exe, "-after-update", strconv.Itoa(os.Getpid()))
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		os.Remove(exe)
		os.Rename(old, exe) // roll back
		return fmt.Errorf("yeni sürüm başlatılamadı: %w", err)
	}
	cmd.Process.Release()
	return nil
}

// afterUpdate runs at startup: if we were started by installUpdate, wait for
// the old process to release Steam, then remove the leftover old exe.
func afterUpdate() (updated bool) {
	if len(os.Args) >= 3 && os.Args[1] == "-after-update" {
		updated = true
		if pid, err := strconv.Atoi(os.Args[2]); err == nil {
			waitPID(uint32(pid), 20*time.Second)
		}
	}
	if exe, err := os.Executable(); err == nil {
		for i := 0; i < 10; i++ {
			if err := os.Remove(exe + ".old"); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	return updated
}

func waitPID(pid uint32, max time.Duration) {
	const synchronize = 0x00100000
	k32 := syscall.NewLazyDLL("kernel32.dll")
	h, _, _ := k32.NewProc("OpenProcess").Call(synchronize, 0, uintptr(pid))
	if h == 0 {
		return // already gone
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	k32.NewProc("WaitForSingleObject").Call(h, uintptr(max/time.Millisecond))
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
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
	"sync/atomic"
	"syscall"
	"time"
)

// appVersion is the running version. Bump it before every release and tag the
// GitHub release with the same number (e.g. v1.1.0). build.sh can override it
// with -ldflags "-X main.appVersion=...".
var appVersion = "1.1.2"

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

// updateHTTP speaks HTTP/1.1 on purpose: over HTTP/2 the parallel range
// requests of fetchFile would share one TCP connection, and some networks
// limit the speed per connection to GitHub's file servers.
var updateHTTP = &http.Client{
	Timeout: 10 * time.Minute,
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		MaxIdleConnsPerHost: updateParts,
		TLSHandshakeTimeout: 15 * time.Second,
	},
}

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
	if err := fetchFile(ctx, info, f, progress); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	// verify what is on disk
	r, err := os.Open(newPath)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	head := make([]byte, 2)
	n, _ := io.ReadFull(r, head)
	h.Write(head[:n])
	_, err = io.Copy(h, r)
	r.Close()
	if err != nil {
		return "", err
	}
	if !bytes.Equal(h.Sum(nil), want) {
		return "", errors.New("indirilen dosya doğrulanamadı (SHA-256 uyuşmuyor), güncelleme iptal edildi")
	}
	if string(head[:n]) != "MZ" {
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
	// A running exe can be renamed but not overwritten. If an earlier
	// ".old" is still in use (e.g. another copy of the program runs from
	// it), step aside to a unique name; afterUpdate cleans them all up.
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
		old = fmt.Sprintf("%s.old-%d", exe, time.Now().UnixNano())
	}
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
		olds, _ := filepath.Glob(exe + ".old*")
		for _, o := range olds {
			for i := 0; i < 10; i++ {
				if err := os.Remove(o); err == nil || os.IsNotExist(err) {
					break
				}
				if !updated {
					break // still in use by another copy: try next start
				}
				time.Sleep(300 * time.Millisecond)
			}
		}
		os.Remove(exe + ".new") // a download that was never installed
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

const (
	updateParts    = 8 // parallel connections
	updatePartTry  = 6 // attempts per part (each resumes where it stopped)
	updateMinSplit = 2 << 20
)

// fetchFile downloads the new exe into f. Some networks limit the speed of
// a single connection to GitHub's file servers (~50-100 KB/s here), so the
// file is fetched in parallel byte ranges; a dropped part resumes where it
// stopped. Falls back to one stream if ranges aren't supported.
func fetchFile(ctx context.Context, info *releaseInfo, f *os.File, progress func(done, total int64)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// one-byte probe: total size, range support, and the final (signed) URL
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.exeURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "SteamKopru-updater")
	req.Header.Set("Range", "bytes=0-0")
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub'a ulaşılamadı: %w", err)
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 16))
	resp.Body.Close()
	total := int64(-1)
	if resp.StatusCode == http.StatusPartialContent {
		if _, after, ok := strings.Cut(resp.Header.Get("Content-Range"), "/"); ok {
			total, _ = strconv.ParseInt(strings.TrimSpace(after), 10, 64)
		}
	}
	if total <= 0 {
		return fetchSingle(ctx, info, f, progress)
	}
	if total > updateMaxSize {
		return errors.New("güncelleme dosyası beklenmedik derecede büyük")
	}
	url := resp.Request.URL.String() // after redirects
	if err := f.Truncate(total); err != nil {
		return err
	}

	parts := int(min(int64(updateParts), max(1, total/updateMinSplit)))
	size := (total + int64(parts) - 1) / int64(parts)
	var done atomic.Int64
	errs := make(chan error, parts)
	for i := 0; i < parts; i++ {
		start := int64(i) * size
		end := min(start+size, total) - 1
		go func() { errs <- fetchRange(ctx, url, f, start, end, &done) }()
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for left := parts; left > 0; {
		select {
		case err := <-errs:
			if err != nil {
				cancel()
				return err
			}
			left--
		case <-tick.C:
			if progress != nil {
				progress(done.Load(), total)
			}
		}
	}
	if progress != nil {
		progress(total, total)
	}
	return nil
}

// fetchRange downloads bytes start..end (inclusive), resuming after errors.
func fetchRange(ctx context.Context, url string, f *os.File, start, end int64, done *atomic.Int64) error {
	buf := make([]byte, 128<<10)
	var lastErr error
	for try := 0; try < updatePartTry && start <= end; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "SteamKopru-updater")
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := updateHTTP.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			lastErr = fmt.Errorf("GitHub yanıtı: %s", resp.Status)
			continue
		}
		for start <= end {
			n, rerr := resp.Body.Read(buf[:min(int64(len(buf)), end-start+1)])
			if n > 0 {
				if _, err := f.WriteAt(buf[:n], start); err != nil {
					resp.Body.Close()
					return err
				}
				start += int64(n)
				done.Add(int64(n))
			}
			if rerr != nil {
				if rerr != io.EOF || start <= end {
					lastErr = rerr
				}
				break
			}
		}
		resp.Body.Close()
	}
	if start <= end {
		return fmt.Errorf("indirme yarıda kesildi: %v", lastErr)
	}
	return nil
}

// fetchSingle is the plain one-connection download.
func fetchSingle(ctx context.Context, info *releaseInfo, f *os.File, progress func(done, total int64)) error {
	resp, err := ghGet(ctx, info.exeURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	total := resp.ContentLength
	if total <= 0 {
		total = info.exeSize
	}
	var done int64
	var last time.Time
	buf := make([]byte, 256<<10)
	src := io.LimitReader(resp.Body, updateMaxSize+1)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if done > updateMaxSize {
				return errors.New("güncelleme dosyası beklenmedik derecede büyük")
			}
			if progress != nil && time.Since(last) >= 100*time.Millisecond {
				last = time.Now()
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return fmt.Errorf("indirme yarıda kesildi: %w", rerr)
		}
	}
}

package app

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCDN plays Steam's CDN and store API in memory, so art tests never
// reach the network. serve answers every request; with serve nil, each
// request hangs until it is cancelled.
type fakeCDN struct {
	serve    http.HandlerFunc
	started  chan string // each request's path as it arrives (when there is room)
	requests atomic.Int32
	inFlight atomic.Int32
}

func (f *fakeCDN) RoundTrip(r *http.Request) (*http.Response, error) {
	f.requests.Add(1)
	f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	select {
	case f.started <- r.URL.Path:
	default:
	}
	if f.serve == nil {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	rec := httptest.NewRecorder()
	f.serve(rec, r)
	return rec.Result(), nil
}

func (f *fakeCDN) client() *http.Client { return &http.Client{Transport: f} }

// fakeJPEG is enough of a JPEG for the content sniffing the store does.
var fakeJPEG = append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), make([]byte, 64)...)

// tmpFiles lists the temporary files left in dir.
func tmpFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var tmp []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			tmp = append(tmp, e.Name())
		}
	}
	return tmp
}

// A cover Steam's client doesn't have comes from the CDN once, is kept in
// the art folder, and later lookups read it from there.
func TestArtDownloadsFromCDN(t *testing.T) {
	cdn := &fakeCDN{serve: func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/730/library_600x900.jpg") || r.URL.Host != "shared.akamai.steamstatic.com" {
			http.NotFound(w, r)
			return
		}
		w.Write(fakeJPEG)
	}}
	dir := filepath.Join(t.TempDir(), "art")
	fp := newFake(t)
	a := newArtStore(dir, discard, cdn.client(), fp.Games, fp.Icons)
	g := Game{ID: "cs2", SteamApp: 730}
	p, err := a.path(t.Context(), g, "cover")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(fakeJPEG) || filepath.Dir(p) != dir {
		t.Fatalf("cover at %s holds %q", p, b)
	}
	if tmp := tmpFiles(t, dir); len(tmp) != 0 {
		t.Errorf("temporary files left: %v", tmp)
	}
	// A fresh store (the next start) finds it on disk.
	b := newArtStore(dir, discard, cdn.client(), fp.Games, fp.Icons)
	if p2, err := b.path(t.Context(), g, "cover"); err != nil || p2 != p {
		t.Fatalf("second start: %s, %v", p2, err)
	}
	if n := cdn.requests.Load(); n != 1 {
		t.Errorf("%d downloads, want 1", n)
	}
	// The CDN has no hero: a miss, remembered.
	if _, err := a.path(t.Context(), g, "hero"); err == nil {
		t.Error("a missing hero was found")
	}
	if _, ok := a.miss["cs2_hero"]; !ok {
		t.Error("miss not remembered")
	}
}

// Close ends the game-art warm-up Run started and waits for it: a download
// still running after Close would write into the art folder later, while
// the service's data folder (or a test's temporary one) is being removed,
// and a shutdown would leave a half-written file (#206).
func TestCloseStopsArtWarmUp(t *testing.T) {
	cdn := &fakeCDN{started: make(chan string, 1)} // every download hangs
	dir := filepath.Join(t.TempDir(), "art")
	_, srv := newRealServer(t, newFake(t), func(c *Config) {
		c.ArtDir, c.ArtClient = dir, cdn.client()
	})
	srv.Run(context.Background()) // only Close can end it
	select {
	case <-cdn.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the warm-up never asked the CDN for a cover")
	}
	srv.Close()
	if n := cdn.inFlight.Load(); n != 0 {
		t.Fatalf("%d art downloads still running after Close", n)
	}
	if tmp := tmpFiles(t, dir); len(tmp) != 0 {
		t.Errorf("temporary files left: %v", tmp)
	}
	// Downloads cut short by the shutdown aren't misses: they said nothing
	// about the art.
	srv.art.mu.Lock()
	defer srv.art.mu.Unlock()
	for _, g := range srv.games {
		if _, ok := srv.art.miss[g.ID+"_cover"]; ok && g.SteamApp != 0 {
			t.Errorf("%s: a download cut short remembered as a miss", g.ID)
		}
	}
}

// A lookup cut short (the page closed while a hero downloads) is
// remembered neither as found nor as a miss: the next one downloads again.
func TestArtCancelledLookupIsRetried(t *testing.T) {
	cdn := &fakeCDN{started: make(chan string, 1)} // the first download hangs
	dir := filepath.Join(t.TempDir(), "art")
	fp := newFake(t)
	a := newArtStore(dir, discard, cdn.client(), fp.Games, fp.Icons)
	g := Game{ID: "cs2", SteamApp: 730}

	ctx, cancel := context.WithCancel(t.Context())
	type result struct {
		p   string
		err error
	}
	first := make(chan result, 1)
	go func() {
		p, err := a.path(ctx, g, "hero")
		first <- result{p, err}
	}()
	select {
	case <-cdn.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the lookup never asked the CDN for the hero")
	}
	cancel()
	var r result
	select {
	case r = <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled lookup never returned")
	}
	if r.err == nil {
		t.Fatalf("a cancelled lookup succeeded: %q", r.p)
	}
	a.mu.Lock()
	_, cached := a.files["cs2_hero"]
	_, missed := a.miss["cs2_hero"]
	a.mu.Unlock()
	if cached || missed {
		t.Fatalf("a cancelled lookup was remembered (found %v, miss %v)", cached, missed)
	}

	// The CDN answers now. The first lookup has returned, so its request no
	// longer reads serve.
	cdn.serve = func(w http.ResponseWriter, r *http.Request) { w.Write(fakeJPEG) }
	p, err := a.path(t.Context(), g, "hero")
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(fakeJPEG) {
		t.Fatalf("retry: hero at %q holds %q", p, b)
	}
	if n := cdn.requests.Load(); n != 2 {
		t.Errorf("%d downloads, want 2 (the cancelled one and the retry)", n)
	}
}

// gatedIcons reads every program's icon only once the test releases it,
// like an icon extraction that doesn't stop with a context.
type gatedIcons struct {
	entered chan string   // the program, as a read starts (when there is room)
	release chan struct{} // closed: reads return
	reads   atomic.Int32
}

func (g *gatedIcons) ExeIcon(path string, size int) (image.Image, error) {
	g.reads.Add(1)
	select {
	case g.entered <- path:
	default:
	}
	<-g.release
	return image.NewNRGBA(image.Rect(0, 0, size, size)), nil
}

// Close waits for the art lookups of requests in flight, and they write
// nothing once it has begun: an icon read for a custom game added after
// Run's warm-up started isn't part of the warm-up, and its write landed in
// the art folder after Close had returned. A second request for the same
// icon, waiting for the first, ends too instead of reading it again.
func TestCloseWaitsForArtRequests(t *testing.T) {
	icons := &gatedIcons{entered: make(chan string, 1), release: make(chan struct{})}
	dir := filepath.Join(t.TempDir(), "art")
	ts, srv := newRealServer(t, newFake(t), func(c *Config) {
		c.Games = nil // nothing to warm up: the game comes later
		c.ArtDir, c.ArtClient = dir, (&fakeCDN{}).client()
		c.Platform.Icons = icons
	})
	released := false
	defer func() {
		if !released {
			close(icons.release) // let the handler end, so the test server can close
		}
	}()
	srv.Run(context.Background())
	exe := filepath.Join(t.TempDir(), "review.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.AddCustomGame(Game{ID: "custom-review", Name: "Review", Exe: exe}); err != nil {
		t.Fatal(err)
	}

	get := func() <-chan int {
		code := make(chan int, 1)
		go func() {
			req, _ := http.NewRequest("GET", ts.URL+"/api/art/custom-review/icon", nil)
			req.Header.Set("Cookie", sessionCookie+"="+testSession)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				code <- 0
				return
			}
			res.Body.Close()
			code <- res.StatusCode
		}()
		return code
	}
	first := get()
	select {
	case <-icons.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never read the program's icon")
	}
	second := get()

	closed := make(chan struct{})
	go func() { srv.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("Close returned while a request was reading an icon")
	case <-time.After(100 * time.Millisecond):
	}
	released = true
	close(icons.release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close never returned once the icon read had")
	}
	icon := filepath.Join(dir, "custom-review_icon.png")
	atClose := fileExists(icon)
	for i, c := range []<-chan int{first, second} {
		select {
		case code := <-c:
			if code != http.StatusNotFound {
				t.Errorf("request %d: %d, want 404 for a lookup cut short", i+1, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("request %d never returned", i+1)
		}
	}
	if !atClose && fileExists(icon) {
		t.Fatal("the icon was written after Close returned")
	}
	if atClose {
		t.Error("a lookup cut short by Close wrote its icon")
	}
	if tmp := tmpFiles(t, dir); len(tmp) != 0 {
		t.Errorf("temporary files left: %v", tmp)
	}
	if n := icons.reads.Load(); n != 1 {
		t.Errorf("%d icon reads, want 1", n)
	}
}

func TestArtFromSteamCache(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "appcache", "librarycache", "730")
	if err := os.MkdirAll(filepath.Join(lib, "abc123"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Steam keeps some files in the app folder and some one level below it.
	os.WriteFile(filepath.Join(lib, "library_hero.jpg"), []byte("hero"), 0o644)
	os.WriteFile(filepath.Join(lib, "abc123", "header.jpg"), []byte("header"), 0o644)

	fp := newFake(t)
	a := newArtStore("", nil, nil, fp.Games, fp.Icons)
	a.steam = func() []string { return []string{root} }
	a.libs = func() []string { return nil }
	g := Game{ID: "cs2", SteamApp: 730}

	for kind, want := range map[string]string{"hero": "hero", "header": "header"} {
		p, err := a.path(t.Context(), g, kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s: got %q", kind, b)
		}
	}
	// Not cached locally and no cache dir to download into: a miss, remembered.
	if _, err := a.path(t.Context(), g, "logo"); err != errNoArt {
		t.Fatalf("logo: want errNoArt, got %v", err)
	}
	if _, ok := a.miss["cs2_logo"]; !ok {
		t.Fatal("miss not remembered")
	}
	if _, err := a.path(t.Context(), g, "bogus"); err != errNoArt {
		t.Fatalf("unknown kind: %v", err)
	}
	// A game without a Steam id and no program on disk has no art at all.
	if _, err := a.path(t.Context(), Game{ID: "custom-x", Processes: []string{"no-such-program.exe"}}, "icon"); err != errNoArt {
		t.Fatalf("icon: %v", err)
	}
}

// A game's icon comes from its running program through the platform's
// detector and icon reader, and is cached as a PNG.
func TestArtIconFromRunningProgram(t *testing.T) {
	fp := newFake(t)
	exe := filepath.Join(t.TempDir(), "mygame.exe")
	os.WriteFile(exe, nil, 0o644)
	fp.Games.SetRunning("mygame.exe")
	fp.Games.SetExe("mygame.exe", exe)
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(1, 1, color.NRGBA{255, 0, 0, 255})
	fp.Icons.Set(exe, img)

	a := newArtStore(t.TempDir(), discard, nil, fp.Games, fp.Icons)
	g := Game{ID: "custom-mygame", Processes: []string{"mygame.exe"}}
	p, err := a.path(t.Context(), g, "icon")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := got.At(1, 1).RGBA(); r != 0xffff {
		t.Errorf("cached icon pixel %v, want the program's red", got.At(1, 1))
	}

	// Without an icon reader that knows the program: no art, not a crash.
	if _, err := newArtStore(t.TempDir(), discard, nil, fp.Games, newFake(t).Icons).path(t.Context(), g, "icon"); err != errNoArt {
		t.Errorf("unknown icon: %v, want errNoArt", err)
	}
}

func TestSteamHostAllowList(t *testing.T) {
	for h, ok := range map[string]bool{
		"shared.akamai.steamstatic.com":  true,
		"cdn.cloudflare.steamstatic.com": true,
		"store.steampowered.com":         true,
		"steamstatic.com.evil.example":   false,
		"evilsteamstatic.com":            false,
	} {
		if steamHost(h) != ok {
			t.Errorf("%s: want %v", h, ok)
		}
	}
}

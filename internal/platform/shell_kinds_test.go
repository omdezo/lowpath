package platform

import (
	"context"
	"errors"
	"log/slog"
	neturl "net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func homeAt(dir string) func() (string, error) { return func() (string, error) { return dir, nil } }

func noHome() (string, error) { return "", errors.New("$HOME is not defined") }

func hasEnv(c command, kv string) bool { return slices.Contains(c.env, kv) }

// argValue is the value of c's argument that starts with prefix.
func argValue(c command, prefix string) string {
	i := slices.IndexFunc(c.args, func(a string) bool { return strings.HasPrefix(a, prefix) })
	if i < 0 {
		return ""
	}
	return strings.TrimPrefix(c.args[i], prefix)
}

// checkLaunchPage checks that the Chromium command c opens a launch page
// in profile that sends the window on to link, and that link (with its
// one-time token) is nowhere on the command line or in the environment,
// and returns the page's path.
func checkLaunchPage(t *testing.T, c command, profile, link string) string {
	t.Helper()
	token := link[strings.LastIndex(link, "=")+1:]
	if all := strings.Join(append(append([]string{c.path}, c.args...), c.env...), " "); strings.Contains(all, token) {
		t.Errorf("launch token on the command line or in the environment: %s %q", c, c.env)
	}
	u, err := neturl.Parse(argValue(c, "--app="))
	if err != nil || u.Scheme != "file" {
		t.Fatalf("--app=%s, want a file: URL", argValue(c, "--app="))
	}
	page := filepath.FromSlash(u.Path)
	if runtime.GOOS == "windows" {
		page = strings.TrimPrefix(page, `\`)
	}
	if filepath.Dir(page) != profile {
		t.Errorf("launch page %s, want one in the profile %s", page, profile)
	}
	b, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	if want := "location.replace(" + strconv.Quote(link) + ")"; !strings.Contains(string(b), want) {
		t.Errorf("launch page %q doesn't send the window to %s", b, link)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(page); fi.Mode().Perm() != 0o600 {
			t.Errorf("launch page mode %v, want 0600", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(profile); fi.Mode().Perm() != 0o700 {
			t.Errorf("profile mode %v, want 0700", fi.Mode().Perm())
		}
	}
	return page
}

// The Linux kinds, in order: WebKitGTK through the system's Python, then a
// Chromium-family browser in app mode with a profile of this run's own.
// The launch link reaches the WebKit helper in its environment, and the
// browser through a launch page only this user can read: never on the
// command line other users can read.
func TestXDGKinds(t *testing.T) {
	dir := t.TempDir()
	x := newFakeExec("/usr/bin/python3", "chromium")
	w := newXDGDesktop(DesktopConfig{ProfileDir: dir, Icon: []byte("png"), Log: testLog()}, x, env(map[string]string{"WAYLAND_DISPLAY": "wayland-0"}), homeAt(dir))
	if len(w.kinds) != 2 || w.kinds[0].name != "webkitgtk" || w.kinds[1].name != "chromium" {
		t.Fatalf("kinds %v", w.kinds)
	}
	url := "http://127.0.0.1:7878/api/session?t=secret"
	c, err := w.kinds[0].command(url)
	if err != nil {
		t.Fatal(err)
	}
	if c.path != "/usr/bin/python3" || !slices.Equal(c.args[:2], []string{"-I", "-c"}) || !strings.Contains(c.args[2], "WebKit") {
		t.Errorf("webkit command %s", c)
	}
	if strings.Contains(strings.Join(c.args, " "), "secret") || !hasEnv(c, "LOWPATH_URL="+url) {
		t.Errorf("launch link not passed in the environment only: args %q env %q", c.args, c.env)
	}
	if !hasEnv(c, "LOWPATH_ICON="+filepath.Join(dir, "lowpath.png")) {
		t.Errorf("no icon in %q", c.env)
	}

	cc, err := w.kinds[1].command(url)
	if err != nil {
		t.Fatal(err)
	}
	if cc.path != "/usr/bin/chromium" || !slices.Contains(cc.args, "--class=lowpath") {
		t.Errorf("chromium command %s", cc)
	}
	profile := argValue(cc, "--user-data-dir=")
	if filepath.Dir(profile) != filepath.Join(dir, "chromium") {
		t.Errorf("profile %q, want one under the window profile folder", profile)
	}
	page := checkLaunchPage(t, cc, profile, url)
	// ShowWindow reuses the same profile, so the running browser takes it,
	// with a page of its own for the fresh link.
	again, _ := w.kinds[1].command("http://127.0.0.1:7878/api/session?t=again")
	if argValue(again, "--user-data-dir=") != profile {
		t.Errorf("second window with another profile: %s", again)
	}
	if checkLaunchPage(t, again, profile, "http://127.0.0.1:7878/api/session?t=again") == page {
		t.Error("second window reuses the first one's launch page")
	}
	w.kinds[1].cleanup()
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Error("profile left after the windows closed")
	}

	// Nothing installed: each kind says what is missing.
	none := newXDGDesktop(DesktopConfig{ProfileDir: dir}, newFakeExec(), env(map[string]string{"DISPLAY": ":0"}), homeAt(dir))
	for _, k := range none.kinds {
		if _, err := k.command("u"); err == nil {
			t.Errorf("%s available with nothing installed", k.name)
		}
	}

	// Everything installed but no graphical session (a TTY or ssh): no
	// window program is started, so the app falls back to the browser or
	// the printed address instead of waiting for an invisible window.
	tty := newXDGDesktop(DesktopConfig{ProfileDir: dir}, newFakeExec("/usr/bin/python3", "chromium"), env(nil), homeAt(dir))
	for _, k := range tty.kinds {
		if _, err := k.command("u"); err == nil || !strings.Contains(err.Error(), "no graphical session") {
			t.Errorf("%s without a display: %v", k.name, err)
		}
	}
}

// NVIDIA's driver needs WebKitGTK's DMA-BUF renderer off, unless the user
// set the variable themselves.
func TestWebKitGTKNvidia(t *testing.T) {
	x := newFakeExec("python3")
	k := webkitGTKKind(DesktopConfig{}, x, env(nil))
	c, _ := k.command("u")
	if c.path != "/usr/bin/python3" {
		t.Errorf("python from PATH: %s", c.path)
	}
	if fileExists("/proc/driver/nvidia/version") != hasEnv(c, "WEBKIT_DISABLE_DMABUF_RENDERER=1") {
		t.Errorf("DMA-BUF switch %q doesn't follow the NVIDIA driver", c.env)
	}
	k = webkitGTKKind(DesktopConfig{}, x, env(map[string]string{"WEBKIT_DISABLE_DMABUF_RENDERER": "0"}))
	if c, _ := k.command("u"); slices.ContainsFunc(c.env, func(e string) bool { return strings.HasPrefix(e, "WEBKIT_DISABLE_DMABUF_RENDERER") }) {
		t.Errorf("user's own setting overridden: %q", c.env)
	}
}

// A snap browser (Ubuntu's Chromium) may not write to ~/.cache, so its
// profile goes in its snap folder.
func TestSnapChromiumProfile(t *testing.T) {
	home := t.TempDir()
	x := newFakeExec("/snap/bin/chromium")
	k := xdgChromiumKind(DesktopConfig{ProfileDir: filepath.Join(home, ".cache", "Lowpath", "window")}, &snapExec{x}, homeAt(home))
	c, err := k.command("u")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "snap", "chromium", "common", "lowpath-window")
	if !slices.ContainsFunc(c.args, func(a string) bool { return strings.HasPrefix(a, "--user-data-dir="+want) }) {
		t.Errorf("snap profile not under %s: %s", want, c)
	}
	k = xdgChromiumKind(DesktopConfig{}, &snapExec{x}, noHome)
	if _, err := k.command("u"); err == nil {
		t.Error("snap browser without a home folder")
	}
}

type snapExec struct{ *fakeExec }

func (s *snapExec) LookPath(name string) (string, error) {
	if name == "chromium" {
		return "/snap/bin/chromium", nil
	}
	return s.fakeExec.LookPath(name)
}

func TestSnapName(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "chromium-browser")
	os.WriteFile(wrapper, []byte("#!/bin/sh\n# transitional package\nexec /snap/bin/chromium \"$@\"\n"), 0o755)
	plain := filepath.Join(dir, "google-chrome")
	os.WriteFile(plain, []byte("#!/bin/bash\nexec -a \"$0\" /opt/google/chrome/chrome \"$@\"\n"), 0o755)
	binary := filepath.Join(dir, "brave")
	os.WriteFile(binary, []byte("\x7fELF..."), 0o755)
	for path, want := range map[string]string{
		"/snap/bin/chromium":                   "chromium",
		"/snap/bin/brave.browser":              "brave",
		"/snap/chromium/2900/usr/lib/chromium": "chromium",
		wrapper:                                "chromium",
		plain:                                  "",
		binary:                                 "",
		filepath.Join(dir, "missing"):          "",
	} {
		if got := snapName(path); got != want {
			t.Errorf("snapName(%s) = %q, want %q", path, got, want)
		}
	}
}

// Profiles of runs that are gone are removed; this run's and a running
// one's stay.
func TestRunProfileCleansLeftovers(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"999999999", "not-a-pid"} {
		os.MkdirAll(filepath.Join(base, name), 0o700)
	}
	mine := runProfile(base)
	if filepath.Base(mine) != strconv.Itoa(os.Getpid()) {
		t.Errorf("profile %q not named after this process", mine)
	}
	if _, err := os.Stat(filepath.Join(base, "999999999")); !os.IsNotExist(err) {
		t.Error("a dead run's profile was kept")
	}
	if _, err := os.Stat(filepath.Join(base, "not-a-pid")); err != nil {
		t.Error("a folder that isn't a run's profile was removed")
	}
}

func itoa(n int) string {
	return strings.TrimLeft(strings.Repeat(" ", 0)+string(rune('0'+0)), "0") + fmtInt(n)
}

func fmtInt(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return fmtInt(n/10) + string(rune('0'+n%10))
}

// macOS: the WKWebView helper (osascript) first, loading localhost (App
// Transport Security exempts it, not 127.0.0.1), then Chromium-family
// browsers in ~/Applications or /Applications.
func TestMacKinds(t *testing.T) {
	home := t.TempDir()
	x := newFakeExec("/usr/bin/osascript", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
	w := newMacDesktop(DesktopConfig{ProfileDir: home, Log: testLog()}, x, homeAt("/Users/p"))
	c, err := w.kinds[0].command("http://127.0.0.1:7878/api/session?t=secret")
	if err != nil {
		t.Fatal(err)
	}
	if c.path != "/usr/bin/osascript" || !slices.Equal(c.args[:2], []string{"-l", "JavaScript"}) || !strings.Contains(c.args[3], "WKWebView") {
		t.Errorf("wkwebview command %s", c)
	}
	if !hasEnv(c, "LOWPATH_URL=http://localhost:7878/api/session?t=secret") || strings.Contains(strings.Join(c.args, " "), "secret") {
		t.Errorf("launch link: args %q env %q", c.args, c.env)
	}
	cc, err := w.kinds[1].command("u")
	if err != nil {
		t.Fatal(err)
	}
	if cc.path != "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge" {
		t.Errorf("mac chromium at %q", cc.path)
	}
	if w.browser("u").path != "/usr/bin/open" {
		t.Error("browser isn't open(1)")
	}
	if d := w.dialog("Lowpath", `it said "no"`); len(d) != 1 || d[0].args[len(d[0].args)-1] != `it said "no"` {
		t.Errorf("dialog command %v: the message must be an argument, not script source", d)
	}
}

// The whole Chromium window on the fake program runner, on Linux and
// macOS: no program the app starts, for the first window or for one more
// on a second start, has the launch link on its command line. Each page
// goes once it has had time to load, and the profile when the window
// closes.
func TestChromiumWindowKeepsLaunchLinkOffCommandLine(t *testing.T) {
	// The pages' timers, run when the test says rather than after a minute.
	var mu sync.Mutex
	var expiries []func()
	expire := expireLaunchPage
	defer func() { expireLaunchPage = expire }()
	expireLaunchPage = func(d time.Duration, remove func()) {
		if d != launchPageLife {
			t.Errorf("launch page removed after %v, want %v", d, launchPageLife)
		}
		mu.Lock()
		expiries = append(expiries, remove)
		mu.Unlock()
	}
	for _, os_ := range []string{"linux", "darwin"} {
		t.Run(os_, func(t *testing.T) {
			dir := t.TempDir()
			var w *AppWindows
			var x *fakeExec
			if os_ == "linux" {
				x = newFakeExec("chromium") // no python3: WebKitGTK can't open
				w = newXDGDesktop(DesktopConfig{ProfileDir: dir, Log: testLog()}, x, env(map[string]string{"DISPLAY": ":0"}), homeAt(dir))
			} else {
				x = newFakeExec("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome") // no osascript
				w = newMacDesktop(DesktopConfig{ProfileDir: dir, Log: testLog()}, x, homeAt(dir))
			}
			w.grace = 50 * time.Millisecond
			first := "http://127.0.0.1:7878/api/session?t=" + strings.Repeat("a", 64)
			done := runAsync(w, context.Background(), first)
			waitStarted(t, x, 1)
			// A second start, once the window counts as open.
			second := "http://127.0.0.1:7878/api/session?t=" + strings.Repeat("b", 64)
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				err := w.ShowWindow(second)
				if err == nil {
					break
				}
				if !errors.Is(err, ErrNoWindow) || time.Now().After(deadline) {
					t.Fatal(err)
				}
			}
			ps := waitStarted(t, x, 2)
			profile := argValue(ps[0].cmd, "--user-data-dir=")
			pages := []string{checkLaunchPage(t, ps[0].cmd, profile, first), checkLaunchPage(t, ps[1].cmd, profile, second)}
			ps[1].exit(nil) // the browser hands the window to its running process

			mu.Lock()
			due := expiries
			expiries = nil
			mu.Unlock()
			if len(due) != len(pages) {
				t.Fatalf("%d launch pages set to expire, want %d", len(due), len(pages))
			}
			for _, remove := range due {
				remove()
			}
			for _, p := range pages {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Errorf("launch page %s still there after it expired", p)
				}
			}
			ps[0].exit(nil) // the user closes the window
			if err := waitDone(t, done); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(profile); !os.IsNotExist(err) {
				t.Error("profile left after the window closed")
			}
		})
	}
}

// A launch page is only written as a new file in a real folder: never
// through a symlink put where the page or its folder goes.
func TestLaunchPageRefusesLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	base := t.TempDir()
	elsewhere := t.TempDir()
	link := filepath.Join(base, "profile")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	if _, err := writeLaunchPage(link, "http://127.0.0.1:1/api/session?t=x"); err == nil {
		t.Error("launch page written into a symlinked folder")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote %v through the link", entries)
	}
	// A folder open to others is closed before the page goes in.
	open := filepath.Join(base, "open")
	os.Mkdir(open, 0o777)
	os.Chmod(open, 0o777)
	page, err := writeLaunchPage(open, "http://127.0.0.1:1/api/session?t=x")
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(open); fi.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v, want 0700", fi.Mode().Perm())
	}
	// O_EXCL: a file or a symlink already at the page's name is never
	// opened, so a link planted there can't send the page elsewhere.
	os.Remove(page)
	name := launchPageName
	defer func() { launchPageName = name }()
	launchPageName = func() string { return filepath.Base(page) }
	target := filepath.Join(elsewhere, "stolen")
	if err := os.Symlink(target, page); err != nil {
		t.Fatal(err)
	}
	if _, err := writeLaunchPage(open, "http://127.0.0.1:1/api/session?t=x"); err == nil {
		t.Error("launch page written over a planted symlink")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Error("wrote through a planted symlink")
	}
	os.Remove(page)
	os.WriteFile(page, []byte("planted"), 0o644)
	if _, err := writeLaunchPage(open, "http://127.0.0.1:1/api/session?t=x"); err == nil {
		t.Error("launch page written into a planted file")
	}
	if b, _ := os.ReadFile(page); string(b) != "planted" {
		t.Errorf("planted file now holds %q", b)
	}
}

// A folder someone else owns (another user who made it first under a
// shared parent) gets no page. Only root can give a folder away, so this
// runs as root only.
func TestLaunchPageRefusesOthersFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() != 0 {
		t.Skip("needs root to make a folder of another user")
	}
	theirs := filepath.Join(t.TempDir(), "theirs")
	os.Mkdir(theirs, 0o700)
	if err := os.Chown(theirs, 54321, 54321); err != nil {
		t.Skip(err)
	}
	if _, err := writeLaunchPage(theirs, "http://127.0.0.1:1/api/session?t=x"); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Errorf("writeLaunchPage into another user's folder: %v", err)
	}
	if entries, _ := os.ReadDir(theirs); len(entries) != 0 {
		t.Errorf("wrote %v into another user's folder", entries)
	}
}

// A Chromium window whose launch page can't be written safely doesn't open:
// RunWindow says why, logs a warning, and starts no browser.
func TestChromiumWindowWithoutLaunchPage(t *testing.T) {
	dir := t.TempDir()
	// The profile's folder is a file: no page can go in it.
	os.WriteFile(filepath.Join(dir, "chromium"), nil, 0o600)
	var log strings.Builder
	x := newFakeExec("chromium")
	w := newXDGDesktop(DesktopConfig{ProfileDir: dir, Log: slog.New(slog.NewTextHandler(&log, nil))}, x, env(map[string]string{"DISPLAY": ":0"}), homeAt(dir))
	err := w.RunWindow(context.Background(), "http://127.0.0.1:7878/api/session?t=x")
	if !errors.Is(err, ErrNoWindow) || !strings.Contains(err.Error(), "no launch page") {
		t.Errorf("RunWindow = %v, want ErrNoWindow saying there's no launch page", err)
	}
	if len(x.procs()) != 0 {
		t.Errorf("started %v", x.procs()[0].cmd)
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "kind=chromium") {
		t.Errorf("no warning logged: %s", log.String())
	}
}

// The page's script is the link as a JavaScript string, so nothing in it
// can end the script early.
func TestLaunchPageEscapes(t *testing.T) {
	page, err := writeLaunchPage(t.TempDir(), `http://127.0.0.1:1/</script><script>alert(1)//`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(page)
	if strings.Count(string(b), "</script>") != 1 {
		t.Errorf("link not escaped in %s", b)
	}
}

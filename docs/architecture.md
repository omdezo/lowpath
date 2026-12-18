# Architecture

Goal: turn the simulator into an app that optimizes **real game traffic on
Windows**. Pick a game, press Boost, launch the game: its UDP packets are
captured transparently (no game settings to change), sent over real relay
servers with multipath duplication, and the replies are put back into the
game's socket. The UI shows real before/after numbers.

This document describes how the pieces fit together and the contracts between
them (packages, wire protocol, HTTP API). Keep it in sync with the code: a
change to a contract updates this file in the same pull request. What comes
next is in the [roadmap](roadmap.md).

## What "works" means for this MVP

1. `Lowpath.exe` is one self-contained Windows binary. Double-click → UAC
   prompt → desktop window (WebView2) with the existing UI.
2. **Route mode** (default): WinDivert captures outbound IPv4 UDP sent by the
   selected game's processes and tunnels it. Everything else on the PC is
   untouched. TCP and IPv6 stay direct (documented limitation).
3. Relays are real servers the user adds in Settings → Relays (address + key).
   A built-in **loopback test relay** (an egress inside Lowpath.exe on
   127.0.0.1) lets anyone verify capture end to end without a server.
4. `relay` runs on a Linux VPS with an access key; `deploy/deploy-relay.ps1`
   installs it over SSH as a systemd service.
5. Before = ICMP ping from this PC to the game server. After = multipath
   probe RTT to the egress relay + the egress relay's ICMP ping to the game
   server. If the server ignores ping, the UI says so instead of inventing a
   number.
6. `lpcheck.exe` (a tiny STUN client) proves the route: run it as a custom
   game and it prints the public IP the internet sees — the relay's IP when
   Lowpath is routing it.
7. Demo mode (`-demo`) keeps the simulated network for showing the product
   without servers.
8. Lowpath is free and open source (MIT). There are no accounts, sign-up,
   trials, plans, paywall, billing or device limits: the app opens straight
   into the game library and Apply/Boost is always available. The only gate
   on the API is the per-launch local session below, which keeps other
   programs on the PC out; it is not a login.

## Overlay protocol v2 (done — `internal/proto`)

- Header gains `Token uint64` right after `type`. `proto.TokenFromKey(key)`
  derives it; `0` = open relay. Relays started with a key drop every packet
  whose token differs. Forwarding hops pass packets through untouched.
- A `TProbe` may carry `Addr` = the game server. The egress replies with
  `TProbeReply` (same header, type changed) whose payload is
  `proto.AppendServerRTT(nil, rtt)`; `-1` → unknown. Clients decode with
  `proto.ParseServerRTT(payload)`.
- Sequence numbers are per flow and direction. The egress starts each
  flow's downstream numbering at a random value, and `dedup.Window` treats a
  number `dedup.RestartGap` (4 × window) or more behind its newest one as a
  new sender (relay restart, egress failover) and starts over instead of
  rejecting it as too old.
- `TStats` (type 4, egress → client, `internal/tstats`): about once a second
  the egress sends each live return address of a flow that settled new
  numbers a report of the flow's upstream lanes (header: the data flow's
  id and token, `seq` = report counter, `ts` = relay clock, `addr` = game
  server). Payload (version 1, big endian): `self` (the lane this copy went
  down, so the client maps lanes to its paths), direction, cumulative
  `seqs` / `lost` (numbers no lane delivered), per lane `{index, id,
  expected, lost, late, n00, n01, n10, n11, jitter_us}` and per lane pair
  `{a, b, both, lost_a, lost_b, joint}`; at most 813 bytes. Counters are
  cumulative, as in RTCP receiver reports, so a lost report loses nothing;
  `tstats.Stats.Since` takes a window. Older clients ignore the type.

## Platform layer — `internal/platform`, `internal/owner`

Everything OS-specific sits behind small interfaces in `internal/platform`,
so the engine, the app and the UI are the same on every OS. `platform.Native()`
returns the implementation chosen at build time (`native_windows.go`,
`native_other.go`); `app.Config.Platform` takes it (nil = `Native()`), and
tests pass `internal/platform/fakeplatform` instead, which runs the whole app,
route mode included, without admin rights, a driver or a particular OS.

```go
type Platform struct {
    OS         string          // runtime.GOOS of the implementation
    Capture    CaptureBackend  // = capture.Backend
    Owners     OwnerResolver   // = owner.Resolver
    Privileges Privileges
    Games      GameDetector
    Icons      IconProvider
    Paths      Paths
    Flows      FlowWatcher
    Inventory  SystemInventory // = compat.System
    Service    ServiceManager  // the background service (LowpathSvc)
    ServiceAPI ServiceAPI      // the channel between the window and the service
    WiFi       WiFi            // = diag.WLAN
    Conns      Connections     // = diag.ConnStats: per-connection TCP bytes
}
type Privileges interface {
    Elevated() bool                // administrator (Windows) or root
    CanElevate() bool              // Relaunch can show a prompt
    Relaunch(args []string) error  // ErrElevateCancelled when declined
}
type GameDetector interface {
    Running() (map[string]bool, error) // lower-case image names; an unreadable process list is an error, never "nothing runs"
    RunningExe(names []string) string  // "" = none, or the OS won't tell
    SteamLibraries() []string
    SteamRoots() []string
    WinePrefixes() []string            // drive_c of Wine/Proton prefixes (none on Windows)
    LauncherInstalls() []string        // game folders launchers report (Heroic/Legendary)
}
type IconProvider interface{ ExeIcon(path string, size int) (image.Image, error) }
type FlowWatcher interface {
    // every process's UDP/TCP sends and receives (addresses, ports, size;
    // never payload) until Close; detect.ErrNeedAdmin / errors.ErrUnsupported
    Watch(onEvent func(detect.FlowEvent)) (detect.FlowWatch, error)
    // stops a watch an earlier run left behind (once, at start-up, before
    // the first Watch); (false, nil) when there is none or nothing outlives
    // its process
    Reset() (bool, error)
}
type Paths interface {
    DataDir() (string, error)   // settings, relays, learned servers
    CacheDir() (string, error)  // rebuildable (window profile)
    LogDir() (string, error)    // log, crash reports
    DriverDirs(elevated bool) ([]string, []error) // elevated: protected folders only
    ServiceDataDir() (string, error) // the service's state and log (machine-wide)
}
type ServiceManager interface {
    State() (ServiceState, error)    // {Installed, Running, PID, Exe}; no admin rights
    Start() error                    // users may start it (granted at install)
    Install(cfg ServiceConfig) error // {Exe, Args, DataDir, Seed}; ErrNeedAdmin unelevated
    Uninstall() error
}
type ServiceAPI interface {
    Listen() (net.Listener, error)              // fails if another process holds the name
    Dial(ctx context.Context) (net.Conn, error) // ErrServiceNotRunning, ErrNotService
    String() string
}
type ServiceRunner interface { // platform.NewServiceRunner(); not part of Platform
    Run(name string, run func(ctx context.Context) error) (ok bool, err error)
}
```

| Part | Windows | Linux, macOS (today) |
|---|---|---|
| Capture | `capture.WinDivert` (64-bit only; `ErrNoDriver` on arm64) | Linux `capture.TUN`: TUN device + nftables mark + `ip rule` (root or `CAP_NET_ADMIN` and `CAP_NET_RAW`; see below). macOS `capture.Unavailable`: route mode says "packet capture isn't available on this system yet" (utun backend: #42) |
| Owners | `owner.Windows`: `GetExtendedUdpTable(UDP_TABLE_OWNER_PID)` + Toolhelp32 | Linux `owner.Procfs`: `/proc/net/udp{,6}` inodes matched to `/proc/<pid>/fd` `socket:[inode]` links. macOS `owner.Darwin`: `kern.proc.all`, then `proc_pidinfo(PROC_PIDLISTFDS)` + `proc_pidfdinfo(PROC_PIDFDSOCKETINFO)` through the `proc_info` syscall (no cgo). Own user's processes only, no root. Other OSes: `owner.Unsupported` |
| Privileges | `platform.UAC`: process token, `ShellExecute "runas"` | Linux `platform.Polkit`: one `pkexec setcap cap_net_admin,cap_net_raw+ep <program>` prompt, then the program starts again as the same user (a program file the user owns is made `0700` first; not offered on a `nosuid` or read-only filesystem, under `no_new_privs`, or without pkexec and setcap). macOS `platform.AdminPrompt`: `osascript` "do shell script ... with administrator privileges" restarts it as root (offered once route mode exists there, #42). Elevated = euid 0 |
| Games, Icons | `detect.System`: Toolhelp32, Steam under Program Files, exe icons | `detect.System` over `owner.Table` (every name a process goes by: short name, program file, argv[0], so Proton games match their `.exe`); Steam (native, Flatpak, Snap; `~/Library/Application Support/Steam`), Wine prefixes (Proton `compatdata`, Lutris, Heroic, Bottles, CrossOver, Whisky, `~/.wine`), Legendary installs; no icons yet |
| Paths | `%APPDATA%\Lowpath` (data and log), `%LOCALAPPDATA%\Lowpath`; driver in `FOLDERID_ProgramFiles\Lowpath\driver` | `os.UserConfigDir`/`UserCacheDir` + `Lowpath` (XDG, `~/Library/...`); log in `$XDG_STATE_HOME/Lowpath` (`~/.local/state`) or `~/Library/Logs/Lowpath`; no driver |
| Flows | `detect.KernelNetwork`: ETW real-time session on Microsoft-Windows-Kernel-Network (needs administrator rights) | `ErrUnsupported` (#43) |
| Conns | `ErrUnsupported`: `GetPerTcpConnectionEStats` returns data bytes only after `SetPerTcpConnectionEStats` enabled collection, which needs administrator rights, and so does the Kernel-Network ETW session; `GetExtendedTcpTable` needs none but has no byte counts | Linux: `sock_diag` (`NETLINK_SOCK_DIAG`, `SOCK_DIAG_BY_FAMILY` with `INET_DIAG_INFO`): every TCP socket of the namespace with `tcp_info`'s `tcpi_bytes_acked` / `tcpi_bytes_received` (Linux 4.1+), no capability needed; owners from `/proc/<pid>/fd` for this user's processes, looked up only for the busiest connections and cached by inode. macOS: `ErrUnsupported` (`net.inet.tcp.pcblist_n` has per-socket counts in private layouts) |
| Inventory | `compat.NewSystem`: service manager list (`SC_MANAGER_ENUMERATE_SERVICE`), registry Uninstall and service keys, `GetAdaptersAddresses`, the internet route from `diag.NetStats`; no admin rights | processes, `net.Interfaces` and the route; services and installed programs `ErrUnsupported` (the boosters are Windows programs) |
| Service | `platform.WindowsService` (service control manager, `svc/mgr`), `platform.Pipe` on `\\.\pipe\lowpath` (go-winio), `platform.SCMRunner` (`svc.Run`); data in `%ProgramData%\Lowpath` | `platform.NoServiceManager` (`ErrUnsupported`; systemd and launchd units later), `platform.SocketAPI` on `/run/lowpath/api.sock` (`/var/run/lowpath/api.sock` on macOS, which has no `/run`; 0666, in a root-only folder; each connection's account is checked with `SO_PEERCRED` or `LOCAL_PEERCRED`: root, the service's own account and accounts with a logind or utmpx session are served, others get 403 (`platform.SessionPolicy`), and the window refuses a socket root doesn't serve), data in `/var/lib/lowpath`; `lowpathsvc run` serves in the foreground |

Rules: a part not built for an OS fails with an error matching
`errors.ErrUnsupported` (`divert.ErrUnsupported` matches it too) and the API
turns that into an explanation (501 `unsupported`, or the capture reason),
never an empty list presented as real. No package-level mutable state: each
implementation is a type with a constructor, and its dependencies (owner
resolver, privilege check, driver folders) are passed in.

### Desktop shell

`cmd/lowpath` puts the UI in front of the user through two more interfaces,
which `main` builds next to `Native()` (`platform.NewDesktop`,
`platform.NewInstance`); its tests pass fakes.

```go
type Desktop interface {
    RunWindow(ctx context.Context, url string) error // until closed; ErrNoWindow at once
    ShowWindow(url string) error  // a second start: raise, or open one more at url
    OpenBrowser(url string) error
    ShowError(title, msg string)
    AddToAppMenu(exe string) error // Linux: a desktop entry; elsewhere nothing
}
type Instance interface {
    Serve(onShow func()) (io.Closer, error) // the copy that runs
    Signal() bool                          // a later start: "show your window"
}
```

| | Windows | Linux | macOS |
|---|---|---|---|
| Window | `platform.WebView2`, in-process, on the main thread | `platform.AppWindows`: WebKitGTK through the system's Python and PyGObject (GTK 4 with WebKit 6.0, else GTK 3 with WebKit2 4.1 or 4.0; `webkitgtk.py`), else a Chromium-family browser in app mode (`--app`, a profile of this run's own, so its process is the window; a snap browser's profile goes in `~/snap/<name>/common`), else `xdg-open` | `platform.AppWindows`: a WKWebView window through `osascript -l JavaScript` (`wkwebview.js`, loading `localhost` so App Transport Security allows plain HTTP), else Chromium-family apps in `/Applications`, else `open` |
| Second start | the running copy's window found by class and title, brought forward | a Unix socket per UI address in `$XDG_RUNTIME_DIR/lowpath` (else a 0700 folder in the temporary folder); the running copy opens another window with a fresh one-time launch link (`Server.NewLaunchPath`; the link never travels over the socket) | the same socket, in the per-user `$TMPDIR` |
| Errors at start | message box | `zenity`, else `kdialog`, and stderr | `osascript` alert, and stderr |
| One click | `Lowpath.exe` | the first windowed start writes `~/.local/share/applications/lowpath.desktop` and the hicolor icon; later starts are in the app menu | `Lowpath.app` (`scripts/macapp`: universal program, `Info.plist`, icon) |

Window programs are child processes, so the app stays cgo-free and builds
for every OS from any OS. A window kind whose program exits with an error
within 2.5 s didn't open (no display, no toolkit) and the next is tried.
The launch link reaches the WebKit helpers in their environment, which other
users can't read, unlike a command line. When the last window closes,
`RunWindow` returns and the app stops the session (capture off) before it
exits; quitting the app sends the windows SIGTERM, then kills one that hangs
after 3 s. SIGHUP (the terminal or session going away) stops the app like
SIGTERM.

Start-up order (`run` in `cmd/lowpath`): the log opens in `Paths.LogDir`;
the UI port is bound, and if a copy already serves it, `Instance.Signal`
asks that copy for its window and this start exits before any prompt; then
the background service is tried (see Background service), and only without
one does the app ask for rights (`Privileges.Relaunch`) and run the engine
itself. Either way the same shell shows the window and answers later
starts; in front of the service the fresh launch links come from
`app.Frontend`, which holds the session, so a second start signs in even
while the service restarts. The single-instance socket is the user's own
and is never put in the service's socket folder (`/run/lowpath`,
`/var/run/lowpath`), whose mode the service relies on.

`internal/owner` is the socket-owner resolver:

```go
type Socket struct{ Local netip.AddrPort; PID uint32 }
type Resolver interface {
    UDPSockets() ([]Socket, error)            // IPv4 and IPv6, no admin rights
    ProcessNames() (map[uint32]string, error) // PID -> image name
}
func ListProcesses(r Resolver, self uint32) ([]Process, error) // "Add game" list; portable

type Program struct{ PID uint32; Name string; Names []string; Exe string }
type Table interface{ Resolver; Programs() ([]Program, error) } // Linux, macOS
```

On Linux and macOS a process's short name is cut to 15 or 16 bytes, and a
Windows game under Wine or Proton runs from the Wine loader with its
Windows path in argv[0] (`C:\...\RocketLeague.exe`). `Program.Names` holds
all of them, `Name` is the game's own (argv[0]'s file for Wine, else the
program file, else the short name), and `Exe` maps a Wine argv[0] through
`$WINEPREFIX/dosdevices`. The catalog's install paths are Windows paths;
`detect.Library.Has` looks them up case-insensitively in each prefix's
`drive_c` and matches their last folder against launcher installs. The
`/proc` reader takes an `fs.FS` and the libproc structures are decoded by
portable functions, so both are tested on every OS against fixtures.

## Capture — `internal/divert`, `internal/capture`

`internal/divert`: pure-Go (no cgo) bindings to WinDivert 2.2.2 via
`syscall.NewLazyDLL` / `windows.NewLazyDLL` with an absolute DLL path.

```go
//go:embed bin/WinDivert.dll bin/WinDivert64.sys   (already in internal/divert/bin)
func Install(dir string) error            // write both files into dir if missing/different (compare bytes), 0644
func Load(dir string) error               // load dir\WinDivert.dll (once)
type Handle struct{ ... }
func Open(filter string, layer Layer, priority int16, flags uint64) (*Handle, error)
func (h *Handle) Recv(buf []byte, addr *Address) (int, error)
func (h *Handle) Send(pkt []byte, addr *Address) (int, error)
func (h *Handle) Shutdown() error; func (h *Handle) Close() error  // Close waits up to 100 ms for calls in flight; a stuck one gets the handle shut down at once and released when it returns
func (h *Handle) SetParam(p Param, v uint64) error
func CalcChecksums(pkt []byte, addr *Address) error
func CompileFilter(filter string, layer Layer) error  // WinDivertHelperCompileFilter; works WITHOUT admin
type Address struct{ ... }  // exact 80-byte WINDIVERT_ADDRESS layout, with accessors Outbound()/SetOutbound(), Loopback(), IPv6(), IfIdx(), SubIfIdx(), SetNetwork(ifIdx, subIfIdx)
var ErrNeedAdmin  // returned by Open on ERROR_ACCESS_DENIED
```
Non-Windows: stub file returning `ErrUnsupported`.

`internal/capture`:

```go
// backend.go: the contract the app uses
type Backend interface {
    Name() string                      // "divert", "none"
    Available() error                  // cheap; ErrNeedAdmin / ErrNoDriver / errors.ErrUnsupported
    Start(cfg Config) (Session, error) // fills in DriverDir and Owners itself
}
type Session interface { Inject(...) error; Stats() Stats; Close() error }
func NewWinDivert(owners owner.Resolver, priv Elevation, dirs DriverLocations) *WinDivert
func NewUnavailable(err error) *Unavailable

type Config struct {
    DriverDir string               // where divert.Install put the files
    Processes []string             // image names to capture, case-insensitive ("cs2.exe")
    PIDs      []uint32             // extra exact PIDs to capture (optional)
    Exclude   []netip.AddrPort     // relay endpoints: never captured
    Owners    owner.Resolver       // who owns each local UDP socket (required)
    OnPacket  func(local, remote netip.AddrPort, payload []byte) bool
        // called for every captured game packet; payload is only valid during
        // the call. true = consumed (tunneled or dropped by kill switch);
        // false = reinject the original packet unchanged (goes out directly).
    Log *slog.Logger
}
func Start(cfg Config) (*Capture, error) // the WinDivert loop; used by WinDivert.Start
func (c *Capture) Inject(local, remote netip.AddrPort, payload []byte) error
    // deliver a reply to the game: builds IPv4+UDP src=remote dst=local,
    // inbound, on the interface the flow's outbound packets used. Goroutine-safe.
func (c *Capture) Stats() Stats  // Captured, Passed, Injected, Errors uint64; GamePIDs []uint32; LastError string (json snake_case tags)
func (c *Capture) Close() error  // must always restore normal networking
```

How it works:
- One WinDivert handle at `LAYER_NETWORK` with a filter like
  `outbound and !loopback and ip and udp and udp.DstPort != 53 and
  ip.DstAddr < 224.0.0.0 and <not private LAN ranges> and <not relay endpoints>`.
  Validate the exact string with `CompileFilter` in a unit test. WinDivert 2.2
  can't negate a parenthesized group, so "not in a range / not a relay" is
  written as `(ip.DstAddr < lo or ip.DstAddr > hi)` and
  `(ip.DstAddr != X or udp.DstPort != P)`; at most 64 relay endpoints go in.
- Per packet: parse IPv4 + UDP (skip fragments, options OK). Owner lookup by
  local UDP port → PID through `Config.Owners` (on Windows
  `GetExtendedUdpTable(UDP_TABLE_OWNER_PID)` and a Toolhelp32 snapshot). Cache port→verdict; refresh the game's
  ports in the background every second so game packets hit the cache; on a
  miss, query synchronously (the very first packet of a game must not leak).
  Never capture our own PID.
- Game packet → `OnPacket`; if it returns false, reinject unchanged.
  Non-game packet → reinject unchanged immediately.
- Remember per flow (local, remote) the `IfIdx/SubIfIdx` for `Inject`.
- `Inject` builds the packet in Go, then `CalcChecksums`, then `Send` with an
  inbound network address.
- Several receive goroutines (2–4) on the handle for throughput.
- Packet parse/build lives in a platform-neutral file with unit tests.

### Fail-open (C5)

A capture that stops working must never leave the game (or the rest of the
PC's UDP) stuck in the driver's queue. Three layers make sure it doesn't:

- **The OS.** When the process ends for any reason (`taskkill /F`, a
  crash, a Go panic) Windows closes its handles; WinDivert's cleanup
  callback then reinjects the packets still queued and its destroy
  callback deletes the handle's WFP filters, so matching traffic goes out
  directly again with nothing left behind. The driver service itself is
  removed by WinDivert at the next reboot.
- **The capture watchdog**, inside `capture.Capture`. Each receive worker
  flips a counter when it starts and finishes a packet (two atomic adds, no
  clock in the hot path); a watchdog goroutine checks every 100 ms and,
  when one packet has been in the handler for `Config.StallLimit` (500 ms),
  stops the capture: shut down receiving, wait at most 200 ms for the
  workers, close the handle. A panic in the packet path (the engine's
  `Send`, owner lookup) is recovered and does the same, and so do 100
  receive errors in a row (driver stopped). Worst case from a stuck engine
  to direct traffic: about 0.8 s. A tick that arrives late (the PC slept)
  restarts the clock instead of counting the sleep. A plain `Close` (Stop)
  waits up to 3 s for workers that are still draining the queue, but stops
  waiting once one has held the same packet for 200 ms: packets older than
  WinDivert's 2 s queue time are dropped, not sent on, when the handle
  closes.
- **The app.** `Session.Done()` closes when the capture has stopped, and
  `Session.Err()` says why when it stopped on its own. The app then ends the
  session (stopping the engine with a 2 s bound, since a stuck engine may
  never return), and the live view's `failsafe` says what happened.

Leftovers from a run that never got to clean up are handled at the next
start: the app keeps `<data>\capture-session.json` (`capture.MarkerFile`:
backend, PID, image name, game, start time) while a route-mode session runs
and removes it on Stop. If the file is there at start and its PID is not a
running process of that name, the app calls `Backend.Recover(marker)`,
removes the file and shows a notice. WinDivert has nothing to undo (see
above); TUN routes and WFP filters from future backends are undone there. A
marker whose process is still running is left alone. A Go crash also writes
its stack to `<data>\crash.log` (`debug.SetCrashOutput`).

```go
type Session interface {
    ...
    Done() <-chan struct{} // closed once capture has stopped, by Close or on its own
    Err() error            // why it stopped on its own; nil after Close
}
type Backend interface {
    ...
    Recover(m Marker) error // undo what a session that never closed left behind
}
```

`internal/capture/failopen_windows_test.go` checks the acceptance on the
real driver (administrator only; skipped otherwise): a helper process
captures the test's UDP to 192.0.2.1 and swallows it, the test kills it
(`Process.Kill` is `TerminateProcess`, as `taskkill /F`) or lets its
handler deadlock, and a lower-priority sniffing handle must see the packets
leave within 1 s.

### Linux: TUN backend — `capture.TUN`, `internal/netlink`

No kernel module: the kernel's TUN device, one nftables table and one
policy-routing rule, all set up over netlink (`internal/netlink`, with
`rtnl` for links, addresses, routes and rules and `nft` for nftables;
pure Go, no `nft` or `ip` programs needed). The packet loop is the same
`capture.Capture` as on Windows, over a TUN device instead of a WinDivert
handle, so owner checks, `OnPacket`, `Inject`, the watchdog and the stats
behave the same.

```
game socket ──sendto──▶ output hook: table ip lowpath, chain out (type route, priority mangle)
                         meta mark != 0              → return   (a VPN's own packets, our resends)
                         not UDP / a fragment        → return
                         daddr in LAN, loopback, CGNAT, link-local, multicast+ → return
                         udp dport 53, a relay endpoint → return
                         udp sport @direct           → return   (ports of other programs)
                         from a user socket          → meta mark set 0x4c50
                       ip rule 5100: fwmark 0x4c50 lookup 19536 → default dev lowpathN
lowpathN ──read──▶ Capture.handle: owner check (/proc) ─▶ game: OnPacket (engine)
                                                       └▶ other: raw socket, mark 0x4c51 → normal route
relay reply ──Inject──▶ write IPv4+UDP into lowpathN ──▶ kernel delivers it to the game socket
```

- **Per process, by socket owner.** The chain can't tell processes apart by
  itself: nftables' `socket cgroupv2` match sees the cgroup a socket was
  *created* in (moving a running game changes nothing, so Boost after
  launch would miss it), and the `socket` expression isn't built into every
  kernel (WSL2's lacks it). So the chain marks every candidate packet except
  those from ports in the `direct` set, and user space decides with the
  same owner table as on Windows (a miss refreshes it, so a new socket's
  first packet is decided correctly). Each refresh (1 s) puts the ports of
  sockets owned only by other programs into `direct`, after which their
  packets never leave the kernel; a port the game shares is left out.
- **Replies.** Written into the TUN, they arrive from the server on that
  device. Reverse-path filtering would drop them: the device gets
  `rp_filter=2` (the kernel takes the larger of `all` and the device's
  value, so loose whatever `all` says) and the address `169.254.76.80/32`
  (filtering, even loose, drops packets on a device without an IPv4
  address). The MTU is 65535, since packets were sized for the route they
  had before the mark moved them. IPv6 is off on the device.
- **Other programs keep their route.** Already-marked packets (WireGuard's
  `fwmark`, Tailscale's) and kernel sockets (no owner, so the `skuid` load
  ends the rule) are never marked; the rule's priority 5100 is ahead of VPN
  catch-alls (wg-quick sits near 32765, Tailscale at 5210+).
- **Big datagrams.** A datagram bigger than the route's MTU reaches the
  TUN whole (the kernel fragments after the output hook), and a raw socket
  with `IP_HDRINCL` never fragments. When the resend fails with EMSGSIZE
  and DF is clear, the backend sends it as IPv4 fragments of 1280 bytes
  (576 if even that is too big).
- **Rights.** Root, or `CAP_NET_ADMIN` and `CAP_NET_RAW` (`sudo setcap
  cap_net_admin,cap_net_raw+ep lowpath`); `Available` reads `CapEff` from
  `/proc/self/status`, and a refusal while setting up is a
  `capture.RightsError` that names them (the UI shows its wording).
  Without root (and without `CAP_SYS_PTRACE`) `/proc` shows the owners of
  this user's sockets only, so the marking rule then also needs `meta
  skuid` to be this user: other users' daemons never come up to user
  space. nftables refusing the table with EPERM after the device was made
  means another running copy owns it, and Start says so; nftables comes
  before the route, so that copy's route is never touched.
- **Fail-open.** Set-up order is device, nftables, address and route, raw
  socket, rule last; Stop removes the rule first, reads what is queued for
  50 ms, then deletes the table and closes the device. When the process
  dies in any way, the kernel deletes the TUN and its route; the rule then
  finds an empty table and the kernel moves on to the next rule, so marked
  packets take the normal route. The table is created with
  `NFT_TABLE_F_OWNER` (Linux 5.12+): it goes with the netlink socket and
  survives a firewall's `nft flush ruleset`. Older kernels refuse the flag
  (EINVAL) and get a plain table, which outlives a killed run, inert.
  `Recover` (and every Start) removes the rule and the table; without the
  rights it reports success only when no `lowpath` device is left. The
  watchdog works as on Windows.
- **Routing other programs remove.** Every second (`Capture.maintain`)
  the device dumps the IPv4 rules and the `ip` tables and puts back what
  is missing: the rule (the device, its route and table 19536 are still
  there, so this is Start's last step), or the table with the direct
  ports it held. systemd-networkd deletes every rule its `.network` files
  don't declare whenever it configures a link
  (`ManageForeignRoutingPolicyRules=`, on by default since systemd 249),
  and VPN scripts flush rules; `nft flush ruleset` passes an owned table
  by but deletes an unowned one (kernels before 5.12). A table of that
  name with another handle was made again by someone else and counts as
  missing (kernels before 4.16 report no handle; the name is all that is
  checked there). Until then the game's packets take the normal route
  (fail-open). Each repair is logged and counted in `Stats.RouteRepairs`
  (*Route fixes* in the live view); when a part can't be put back, or was
  put back more than 5 times within a minute, capture stops with an error
  matching `capture.ErrRouteRemoved`, and the app's fail-open notice says
  another program removed the routing.

`internal/capture/tun_linux_test.go` checks all of it as root, without
touching the machine's network: the test re-runs itself in a new network
namespace joined by a veth pair to a second one with a UDP echo, STUN and
relay server (documentation addresses only). It checks that the game's
packets are captured and the injected replies reach its socket, that other
programs' packets go direct (through user space first, then the kernel's
fast path), Stop, a stuck handler (direct again in about 0.7 s), `kill -9`
of the capturing process as root, as an ordinary user with only the two
capabilities and with an unowned table as kernels before 5.12 make it
(direct again within 60 ms each time; the owned table is gone with the
process, the unowned one stays and diverts nothing), `Recover`, a user
without rights, the rule deleted from outside mid-capture (relayed again
within about 1 s, as root and as the user with two capabilities), `nft
flush ruleset` (an owned table stays; an unowned one is made again within
about 1 s, also when an empty table of that name took its place, and when
another program's socket takes its name in the same transaction, capture
stops with `ErrRouteRemoved` and leaves nothing),
and the acceptance test: the real `lpcheck` (found by name through `/proc`)
routed by the engine through the relay reports the relay's address, while a
copy under another name reports the client's.

### Conflicts with other boosters and VPNs (C7) — `internal/compat`

Two programs rerouting the same packets fight over them, and a silent
capture failure next to ExitLag looks like Lowpath's fault. Lowpath never
fights another driver for the game's packets: it names what is in the way
and says what to do.

`compat.Detector.Scan(ctx)` reads a `compat.System` (the platform's
`Inventory`) part by part and returns a `Report{at, conflicts, unchecked}`:

| What | Found from | Level |
|---|---|---|
| Game boosters: ExitLag, NoPing, WTFast, Mudfish, LagoFast, GearUP, Haste, Pingzapper, Battleping, Kill Ping, Outfox | process name (normalized: "ExitLag.exe" contains "exitlag"; short names such as `haste` match whole names only), service name or display name, Uninstall `DisplayName` | process running: `block`; only its service running: `warn`; installed: `info` |
| WinDivert tools: clumsy | process | `block` (it degrades packets on purpose) |
| WinDivert tools: GoodbyeDPI, zapret (`winws.exe`) | process, service | `warn` (they change web traffic, not usually game UDP) |
| Windows Packet Filter (WinpkFilter), the NDIS filter ExitLag and NoPing install | service `ndisrd`, Uninstall entry | loaded: `warn`; installed: `info`, with how to uninstall it |
| WinDivert loaded by another program | a running service named `WinDivert*` whose `ImagePath` is outside Lowpath's driver folders (`Paths.DriverDirs`) | `warn` |
| A VPN carrying all traffic | the adapter that carries traffic to a public address (Windows: `GetBestInterfaceEx` through `diag.NetStats`; Linux and macOS: `compat.EgressRoute`, the interface owning the source address the kernel picks for a connected UDP socket, which sends nothing, falling back to the `0/0` route) is a VPN; this catches `0/0`, OpenVPN/WireGuard `0/1`+`128/1` and wg-quick's policy routing alike is a VPN: brand words in its name or description (NordLynx → NordVPN, TAP-Windows → OpenVPN, WireGuard, AnyConnect, ...), IANA type PPP/virtual/tunnel, or `tun*`/`wg*`/`utun*` on Linux and macOS; PPPoE, Teredo and ISATAP are not VPNs | `warn`; a split tunnel or a VPN that isn't up is no conflict |

Each conflict carries `found` (the evidence), `action` (one sentence) and
`why` (the "Why?" text). A part that can't be read goes to `unchecked` with
the reason; a part the OS doesn't have (`errors.ErrUnsupported`) is skipped
quietly; offline is no failure.

In the app (`internal/app/conflicts.go`) a `conflictWatch` scans every 15 s
and on demand, one scan at a time; callers wait at most 3 s and otherwise
get the last report with a note, and a panic in an OS call becomes an
`unchecked` line. A missing or stale report never blocks anything (fail
open): Boost is refused only on a scan that finished while it waited. An OS
call that never returns can't be ended; the 30 s limit only cuts the
remaining steps short, and the next scan starts once the call returns.
`POST /api/apply` in route mode checks first, before the rights check,
since restarting as administrator wouldn't help, and answers 409
`conflict` with the blocking conflicts unless `ignore_conflicts` is set
(the UI's "Boost anyway"). Warnings and proxy mode never block. A capture
that fails to start names the running conflicts in its message.

`lowpath -compat-inventory file.json` reads a `compat.Inventory` from a
file instead of the system (read again at every scan, missing file = empty
and offline), so the end-to-end test plays "ExitLag is running" on any PC.

## Engine — capture mode

Keep proxy mode and every existing test passing. Additions:

```go
type PathSpec struct {
    ID, Label, Region, Continent string
    Addr   netip.AddrPort
    Key    string `json:"-"`                // relay access key → token on every packet of this path
    Egress string `json:"egress,omitempty"` // paths sharing an egress relay share this id ("" = one shared group)
}

type Config struct {
    // proxy mode (existing): Listen != ""; Target; Direct (UDP-echo baseline, demo)
    // capture mode: Listen == "" and Deliver != nil
    Deliver func(local, remote netip.AddrPort, payload []byte) // first-copy replies to the game
    ...existing fields...
}

func (e *Engine) Send(local, remote netip.AddrPort, payload []byte) bool
    // capture mode entry point; concurrency-safe; must not retain payload.
    // false only when in fallback with KillSwitch off (caller sends it direct).
```

- Flows keyed by (local, remote). Proxy mode uses remote = Target.
- Every packet a path sends carries `Token: proto.TokenFromKey(spec.Key)`
  (compute once per path).
- **Egress groups:** duplicates may only go to paths with the same `Egress`
  (two egress relays would deliver the same packet to the server twice from
  different IPs). Pick the best path; the active set is the top-k of its
  group. Switch to another group only when the current group has no live
  path (failover), and log an event saying the server will see a new IP.
- **Selection** runs once a second. Start trusts every path (or the Analyze
  seed). A path is judged down on its probes' outcomes (none sent in the
  last 3 s answered, or ≥ 50% loss), never on replies still in flight:
  for up to 3 s after Start (`startGrace`), a path in use none of whose
  probes has an answer or a 1 s timeout yet keeps its place, unless a path
  that has answered can take it. Every path down → fallback (direct, or
  dropped with the kill switch); with all relays dead from the start that
  happens at the 2 s tick, at most about 3 s after Start.
- **Awake time** (#214): probe ages, `Up` and the start grace count the
  time the engine could run, not wall time. A 50 ms heartbeat goroutine
  (`awakeClock`) records a gap of ≥ 500 ms as a stall, plus 250 ms for the
  readers to drain the replies queued meanwhile; the selection loop and
  Snapshot beat with `time.Now()` before judging. A reply whose round trip
  spans a stall counts as delivered (for `Up` and loss) but is no RTT or
  jitter sample. At most 3 s of stalls is taken out of an age, so on a PC
  that keeps stalling dead routes still fall back (fail-open), at most 3 s
  later. `Analyze` uses wall time.
- **Primary server**: the remote with the most upstream packets in the last
  ~5 s. Snapshot lists up to 8 servers.
- **Before** in capture mode: `icmp.Ping` to the primary server's IP, 5 Hz,
  each ping in its own goroutine, recorded in the existing tracker.
  `BeforeKnown` = at least one reply in the window.
- **After**: the after-probe (and per-path probes) carry `Addr` = primary
  server. Replies' server RTT (if present) is added to the sample. Expose
  `ServerLeg` (ms, latest) and `ServerLegKnown`.
- Proxy/demo mode keeps the UDP-echo direct baseline; probes carry Target so
  the demo egress reports its (≈0) leg. `Config.PingBefore` (set by the app
  for proxy mode against a real server) measures "before" with `icmp.Ping` to
  Target instead, and sends the server no echo probes.
- `Analyze(ctx, specs, AnalyzeOptions{Direct netip.AddrPort /*UDP echo, demo*/, Server netip.Addr /*ICMP, real*/}, dur)`
  → `Analysis{Direct Stats, DirectKnown bool, Paths map[string]Stats}`; path
  RTTs include the relay's server leg when known. With no server known,
  `DirectKnown=false` and paths show relay RTT only.
- Snapshot JSON additions: `mode` ("proxy"|"capture"), `servers`
  (`[{addr, pkts_up, pkts_down, last_seen, primary}]`), `server_leg_ms`,
  `server_leg_known`, `before_known`. `listen` is "" in capture mode.
- Stats JSON gains `server_ms` (relay→server leg included in `rtt_ms`, 0 if unknown).
- `samples` is the number of round trips behind `rtt_ms`, `jitter_ms` and
  `server_ms`. A path can be `up` with `samples` 0 (every reply in the
  window spanned a stall): its latency is unknown, not 0 ms. The engine
  ranks it after every measured path, and the UI shows "—" (`rttKnown`).

## Relay, lpcheck, deploy

- `relay.ListenEgress(addr, log)` keeps its signature (open relay, private
  destinations allowed — used by demo, tests and the loopback relay).
  New `relay.ListenEgressOpts(addr string, o Options, log)` with
  `Options{Key string; AllowPrivate bool; Ping func(netip.Addr, time.Duration) (time.Duration, error); PingInterval time.Duration}`.
- Token check when a key is set (silently drop mismatches; count them).
- Block destinations that are loopback, private, link-local, multicast,
  unspecified, CGNAT, reserved, IPv6 forms that embed an IPv4 address
  (NAT64, 6to4, Teredo, IPv4-compatible/translated) or the relay's own
  addresses unless AllowPrivate.
- Limits (a relay is a public service): replies of a flow go to at most 8
  client addresses (the ones used within 3 s of the newest; while the client
  is quiet they keep getting replies until the flow expires); a flow ends
  60 s after its last upstream packet, or 10 s if the server never answered;
  with all 4096 flow slots taken, flows quiet both ways for 10 s are
  reclaimed (at most once a second); server packets over 16 KiB are dropped
  and counted (`too_big`).
- Server-leg pinger: every destination seen in data or probes is pinged
  (first ping immediately, then every PingInterval ≈ 1 s) while it is in use
  (forget after 30 s idle); smoothed RTT (EWMA); unknown after 3 misses.
- Probe replies carry `proto.AppendServerRTT`.
- Lane statistics (`internal/tstats`, roadmap L1): each return address of a
  flow is a lane (slot 0..7; a slot freed by a forgotten address gets a new
  lane id). A `tstats.Tracker` per flow keeps a 1024-number delivery
  bitmap of which lanes delivered each upstream copy, duplicates included.
  A number settles 250 ms after its first copy (or, if none came, after a
  later number's), once every lane has moved past it or been silent for
  1 s. A lane counts as carrying the numbers from its first copy to its
  newest one, so a lane the client adds or drops isn't charged for numbers
  it was never sent; a lane silent for more than 1 s is taken as dropped,
  not as losing (the relay can't tell, until protocol v3's `path_id`).
  From that come per-lane loss `p_A`, joint loss `p_AB` and `ρ = p_AB /
  (p_A·p_B)` per pair (the redundancy policy's ρ: 1 = independent, above 5
  = shared loss), Pearson `φ`, the Gilbert estimates `p01 = n01/(n00+n01)`
  and `p10 = n10/(n10+n11)` (mean burst `1/p10`), late copies (more
  than 250 ms after their number's first copy, even while settling waits
  for a lane; counted lost), and RFC 3550 interarrival jitter per lane
  (`J += (|D| − J)/16`, in arrival order; the client stamps whole
  milliseconds, so a steady path still reads a few hundred microseconds).
  `Options.StatsInterval` (default 1 s, negative = off) paces the `TStats`
  reports; a quiet flow sends none. `Stats` adds `seqs_settled`,
  `seqs_missing` and `tstats_sent`. Downstream lanes are the client's to
  measure with the same `Tracker` (L11).
- `cmd/relay` flags: `-listen :40000`, `-key` (or env `LOWPATH_RELAY_KEY`),
  `-forward host:port` (forwarder hop), `-allow-private`, `-stats 60s`
  (periodic log of flows/packets/drops).
- Forwarding hop: `relay.ListenForwarder(addr string, next netip.AddrPort, log)`
  → `*Forwarder` (`Addr`, `Serve(ctx)`, `Close`, `Stats() ForwarderStats`).
  One socket toward the next hop per client address; only packets that parse
  as overlay headers pass; a client address loses its socket after 60 s quiet
  (10 s if the next hop never answered it); at most 4096, and when full an
  unanswered one is evicted for a newcomer (answered ones never are).
- `cmd/lpcheck`: STUN binding requests (RFC 5389) at 20 Hz to
  `stun.l.google.com:19302` (flag `-server`), runs `-for 10s` (0 = forever);
  prints RTT avg/jitter/loss and the XOR-MAPPED-ADDRESS (public IP:port the
  server saw). Pure stdlib; the message codec is `internal/stun`.
- `deploy/relay/install.sh` (systemd unit `lowpath-relay`, runs as root for
  ICMP, opens UDP port with ufw/firewalld if present, idempotent) and
  `deploy/deploy-relay.ps1 -Server user@host [-Port 40000] [-Key ...]` (uses
  Windows' built-in `ssh`/`scp`; uploads `dist/relay-linux-amd64` or
  `-arm64`; prints the address + key to paste into Lowpath).
- Tests: wrong token dropped, private destination blocked, probe reply carries
  the (fake) pinger's RTT, open relay still works, the limits above, and
  `TStats` counts through two netsim lanes on IPv4 and IPv6 loopback
  matching the links' seeded losses.

## Location and ISP — `internal/stun`, `internal/diag`

- `internal/stun`: the RFC 5389 Binding codec (shared with lpcheck) and
  `Client.Bind(ctx, "udp4"|"udp6", server)`: one transaction, resent with
  the same id after 250 ms, the wait doubling up to 1 s, 4 sends (about
  2.75 s). RFC 5389 suggests 500 ms and 7 sends (39.5 s), too slow for a
  status line. RTT is reported only when the first send was answered (a
  resend is byte-identical, RFC 7982). A socket error (ICMP unreachable)
  ends the round early instead of spinning.
- `diag.Locator` answers "where am I on the internet". Per family (IPv4 and
  IPv6, in parallel) the first `AddrFinder` that answers wins:
  `STUNFinder` (stun.l.google.com:19302 and stun.cloudflare.com:3478 at
  once, first answer wins, 5 s cap including DNS), then RIPEstat
  `whats-my-ip` over HTTPS pinned to that family (for networks that block
  UDP; it ignores `HTTP(S)_PROXY`, which would report the proxy's address). A public address goes to the `NetworkLookup`: RIPEstat
  `network-info` (prefix, origin ASNs), then `as-overview` (holder, split
  into handle and ISP name) and `maxmind-geo-lite` (country, city) in
  parallel; those two may fail alone (`partial`). `CachedLookup` keeps an
  answer per address for 24 h, a partial one 10 min, a failure 30 s, and a
  failure or missing part caused by a timeout or a busy server 3 s.
  Private, CGNAT and loopback answers are never sent to the registry.
- RIPEstat's proxy sometimes holds a request for 5 to 20 s and then
  answers 502, while the same query sent again answers in 0.4 s (its
  `process_time` is about 10 ms either way). So each registry call is
  hedged ("The Tail at Scale"; gRPC's `hedgingDelay`): a second copy goes
  out on a fresh connection after 2.5 s without a reply, or at once after a
  timeout, reset or HTTP 500/502/503/504, and the first good reply wins.
  At most two copies; a 429, an error status, a certificate that does not
  verify or a DNS "no such host" is never repeated; at most 6 requests in
  flight (RIPEstat allows 8 per address) for the whole app, since the
  Network card and the Current server card share one client, and a hedge
  is skipped when none is free. `whats-my-ip` is not hedged.
- One lookup runs at a time, with a 15 s budget that does not depend on a
  caller who gives up; a result is reused for 2 min (an offline or partial
  one for 15 s, one spoiled by a slow or busy registry 4 s) unless
  `refresh=1`.
  States: `ok`; `partial` (IP known, ISP not: `message` says why);
  `offline` (no IP: `message` says why). No IPv6 is normal and only sets
  `ipv6_note`. `retry_after_s` is set when the ISP is unknown only because
  the registry was slow or busy; the Network pane then asks once more by
  itself after that wait (without `refresh`), and says "Trying again…".
- Lowpath never captures its own process, so this is the user's own line
  even while a game is routed through a relay.
- `/api/diagnostics` includes the last location with addresses cut to /24
  (IPv4) and /48 (IPv6), also inside the error texts; it never starts a
  lookup. Lookup errors never repeat the request URL (its query holds the
  address).
- `/api/diagnostics` also carries the current `verdict` (a `Diagnosis`,
  built from the redacted trace).

## Server catalog — `internal/catalog`

Version 1 knows the servers of Valve's SDR games (CS2 730, Dota 2 570,
Deadlock 1422450; `games.json` marks them `"discovery": ["sdr"]`) before
the game starts.

```go
func ParseSDRConfig(appID int, b []byte) (*SDRConfig, error) // SDRConfig{AppID, Revision, POPs []POP}
func Sanitize(pops []POP)                                     // fixes POP.Geo, sets POP.GeoFix
func NewSDRSource(client HTTPDoer, base string) *SDRSource    // Fetch(ctx, appID) ([]byte, error)
func NewPOPProber(p Pinger, now func() time.Time) *POPProber  // Probe(ctx, pops, done func(id, POPPing))
func NewDirCache(dir string) *DirCache                        // Load/Save(key) of the last good download
func NewValveServers(ValveOptions) *ValveServers              // List(appID), Ping(appID), TraceTarget(appID, popID), Close()
```

`*ValveServers` is the app's `ServerLists` (`Config.Servers`): `List`,
`Ping`, `TraceTarget` and `Close`.

- **Source:** `GET https://api.steampowered.com/ISteamApps/GetSDRConfig/v1/?appid=N`
  (no key). 15 s timeout, 4 MiB cap, `{"success":false}` = no list. The
  reply must parse before it replaces anything.
- **Parse:** POP ids `[a-z0-9]{2,12}`, at most 400 POPs and 64 relays each;
  relay addresses must pass `relay.IsPublic` (a hostile reply can't make
  the client ping its own LAN); invalid port ranges are dropped; the desc
  "City (Country)" is split for display.
- **Geo:** Valve's `geo` is `[lon, lat]`. Each POP is checked against the
  city its id/alias names (a table of metro coordinates, used only when the
  city also appears in the desc), or another POP in the same city: within
  300 km it stays, swapped within 300 km it is swapped (`dfra`, `dvie`,
  `dlhr`), otherwise the city's point replaces it (`mad` has a flipped
  longitude, `dsto` sits on Moscow). With no reference only impossible
  values are fixed.
- **Ping:** ICMP echo (`internal/icmp`, no admin on Windows) to up to two
  relays per POP, two requests each, 1.5 s timeout, 8 POPs at a time; the
  best reply is the POP's ping. No reply → `null` plus a note; a ping that
  can't be sent (permission, IPv6) is not counted as loss.
- **Refresh:** `List` never blocks: it answers from memory and starts a
  download when the list is missing or older than 1 h (backoff 30 s → 15
  min on failure) and a ping round when pings are older than 5 min. The
  last good download is kept in `<data>\catalog\sdr-<app>.json`, shown
  (marked `stale`) when Steam can't be reached. A saved time in the future
  (wrong clock) counts as old. `Ping` without a list retries the download
  at once (the card's "Try again"). A new list that lands during a ping
  round gets its own round when that one ends. A 200 reply that isn't a
  config (Wi-Fi login page, proxy) is reported as such.
- **Trace target:** `TraceTarget(appID, popID) (addr, label, ok)` is the
  relay a route trace to a POP goes to ("Trace the route" on the card),
  found by id or alias in the list already held (it never starts a
  download): an IPv4 relay, the family the pings use, else an IPv6 one
  (the trace measures IPv6 too, and says so on a PC without it); `label`
  is "Valve <city> (<id>)". `ok` is false for an unknown list or POP, or
  a POP without relays, which the card lists in `no_relay` and never shows,
  so every POP row can be traced.

## Current server — `internal/app/current.go`

The game page names the server a game is talking to, for every game,
catalog entry or not:

- **Where it comes from**, best first: a running session's flow table
  (`source: "boost"`); otherwise the OS's flow events (`"traffic"`); otherwise
  the last server saved for the game (`"history"`, state `last`). Sessions in
  route mode and the flow watch both save the primary every 5 s (the watch
  only a UDP primary that sent ≥ 10 packets: the saved server is proxy
  mode's endpoint and Analyze's baseline).
- **Flow events** (Windows): an ETW real-time session ("Lowpath Flows") on
  Microsoft-Windows-Kernel-Network `{7dd42a49-5329-4832-8dfd-43d979153a88}`,
  keywords IPv4|IPv6, events 10/11/26/27 (TCP data sent/received) and
  42/43/58/59 (UDP). User data starts `PID u32, size u32, daddr, saddr,
  dport u16, sport u16` (addresses u32 or 16 bytes, all network byte order).
  No packet driver, so it also works next to anti-cheats that refuse
  WinDivert, and it can't break networking. The session opens while a known
  game runs and closes 30 s after the last one exits. A real-time session
  outlives its process, so one left by a crashed Lowpath keeps the provider
  enabled and its buffers filling: `FlowWatcher.Reset` stops it by name
  (`ControlTraceW`, `EVENT_TRACE_CONTROL_STOP`) once at start-up, in the
  background, and no watch opens until it has returned. No session, one
  already stopping and missing rights are not errors (an elevated start
  cleans up), and the session of this process's open watch is never
  stopped. A leftover met later by `StartTraceW` (`ERROR_ALREADY_EXISTS`)
  is stopped and replaced too. Unelevated, opening the session fails with
  `ERROR_ACCESS_DENIED` (`detect.ErrNeedAdmin`) and is retried every 5 min
  (the reset is not retried). A
  session stopped from outside closes `FlowWatch.Done()`; the card then
  shows `watch.state: "error"` and the watch is retried after 30 s. The
  callback only looks the PID up in a map of game PIDs (refreshed every 2 s
  from `Owners.ProcessNames`) and drops the rest.
- **Learning** (`engine.FlowLearner`): the same rules as a session (primary
  = most upstream packets over 5 s, UDP before TCP, ties keep the current
  one, forgotten after 60 s idle). Only sends create servers; a receive
  whose ends are reversed is matched to a known server. Ignored: ports 53,
  80, 443 (also QUIC), 853, 1900, 5353, 5355, loopback, link-local,
  multicast, broadcast.
- **Network**: RIPEstat (`network-info`, `as-overview`, `maxmind-geo-lite`),
  cached 24 h, looked up in the background; private, CGNAT and loopback
  addresses are never sent. The card keeps an answer 1 h and a failure
  1 min, but one spoiled by a timeout or a busy registry (`diag.Transient`,
  `NetworkInfo.Transient`: a failure, or an ISP or city missing for that
  reason) only 3 s, like the cache under it; spoiled lookups in a row wait
  6, 12 … up to 60 s. While an address is looked up again the card keeps
  showing the last answer, and a timeout never replaces a network it
  already knows. `NetworkInfo` gains `lat`/`lon` when GeoLite2
  names a city (a country-only answer's point is its center, useless here).
  The diagnostics report drops them (`Location.Redacted`).
- **City check** (`catalog.CheckGeo`): light in fibre covers ≈ 204 km/ms
  (c / 1.468), so a fastest ping of r ms puts the server within
  r / 2 × 204 km. A database city farther than that plus 250 km (city-level
  geolocation error at both ends) is marked `too_far` ("can't be right");
  with no ping or no city, `unknown`.
- **Ping** (`catalog.LivePinger`): ICMP once a second while the card polls
  (stops 15 s after the last poll), last 30 results: mean, min, standard
  deviation (jitter, as in the routes table), loss. A server that never
  answers gets "—" and "doesn't answer pings", not 100 % loss; IPv6 and
  "can't send" are notes, never loss.

| Method | Path | Response |
|---|---|---|
| GET | /api/games/{id}/current-server | `{state: "live"\|"last"\|"none", source, message, watch: {state: "on"\|"idle"\|"needs_admin"\|"unsupported"\|"error", message}, server: null \| {addr, proto, pkts_up, pkts_down, last_seen, network: NetworkInfo\|null, network_note, looking_up, lan, geo: {state, distance_km, max_km, note}, ping_ms, jitter_ms, loss_pct, sent, received, ping_note, trace?: {id, addr}}, others: [{addr, proto, pkts_up, pkts_down}], you: {city, country}\|null}` |

The snapshot's `servers` entries gain `proto`.

## Diagnostics — `internal/diag`

Measures the user's own connection. Nothing needs admin rights, and every
number can be unknown (`null` in JSON, "—" in the UI) instead of guessed.

```go
type NetStats interface {               // per OS, behind diag.NewNetStats()
    DefaultRoute() (Route, error)       // Route{Index, Name, Gateway netip.Addr, Kind "wifi"|"ethernet"|"other"|""}
    Counters(index int) (Counters, error) // cumulative Rx/TxBytes + link speeds
}
func Rate(prev, cur Counters) (Throughput, bool) // copes with 32-bit wraps
type Prober interface { Name() string; Probe(ctx) (time.Duration, error) } // ICMPProber, TCPProber, FuncProber
type Loader interface { Download(ctx, add func(int64)) error; Upload(...) error; Endpoint() string }
func NewHTTPLoader(HTTPLoaderConfig) (*HTTPLoader, error) // speed.cloudflare.com by default
func NewBloatTest(BloatConfig) *BloatTest; (*BloatTest).Run(ctx, progress) (BloatResult, error)
func NewPassiveDetector(PassiveConfig, LineRate) *PassiveDetector; (*PassiveDetector).Observe(PassiveSample) PassiveState
type TTLPingFunc func(dst netip.Addr, ttl int, timeout time.Duration) (icmp.Reply, error) // icmp.PingTTL
func NewTrace(TraceConfig) *Trace; (*Trace).Run(ctx, progress) (TraceResult, error)
func (TraceResult) Report() string; (TraceResult) Redacted() TraceResult
func NewVerdictEngine(VerdictConfig) *VerdictEngine; (*VerdictEngine).Diagnose(Evidence) Diagnosis
func (DiagnosisReport) Text() string
type ConnStats interface {              // per OS, behind diag.NewConnStats(); platform.Conns
    TCPConns() ([]TCPConn, error)       // TCPConn{ID, Local, Remote, Sent, Received, Ref}; ErrUnsupported
    Owners(conns []TCPConn) map[uint64]uint32 // by ID; other users' sockets left out
}
func NewConnWatch(ConnStats, names, addrs) *ConnWatch; (*ConnWatch).Sample(now, index) (ConnSample, bool) // LAN vs internet bytes/s, top talkers
type WLAN interface {                   // per OS, behind diag.NewWLAN(); platform.WiFi
    Link(index int) (WiFiLink, error)   // RSSI, quality, band, channel, width, PHY, Tx/Rx rate, MLO links
    Survey(index int) (WiFiSurvey, error) // BSS Load of the AP, networks on its channel (scan cache)
    Tune(index int) (WiFiTuning, error) // background scan off + streaming mode on until Close
}
func NewGatewayPinger(GatewayConfig) *GatewayPinger // Run(ctx), Touch(), View() GatewayView, Sample() *GatewaySample
```

- **NetStats.** Windows: `GetBestInterfaceEx` (toward 1.1.1.1, else
  2606:4700:4700::1111; nothing is sent) picks the interface,
  `GetIpForwardTable2` its default gateway (IPv4 preferred, lowest metric),
  `GetIfEntry2Ex` the 64-bit `InOctets`/`OutOctets`. Linux: `/proc/net/route`
  (then `/proc/net/ipv6_route`) and `/sys/class/net/<if>/statistics`, read
  through an `fs.FS` so the parser is tested on every OS. macOS: routing
  sysctl `NET_RT_DUMP` and `NET_RT_IFLIST2` (`if_data64`). Other OSes:
  `ErrUnsupported`.
- **Gateway pinger** (`gateway.go`, roadmap §3.6): ICMP echo to the
  default route's gateway every 50 ms (20 Hz), 1 s timeout, each echo in
  its own goroutine (at most 40 in flight; `IcmpSendEcho` blocks a thread),
  so a silent router never slows the loop. An IPv6-only router (usually
  link-local) is pinged with `icmp.PingTTL` (hop limit 64) and the
  interface index as its zone. It runs while `Touch` was called in the last
  15 s (the Diagnostics tab polls) or `Hold` says a boost runs, and stops
  while `Pause` names a reason (the bufferbloat test, which pings the router
  itself while it fills the line). The route is read again every 2 s: a new
  interface or gateway (Wi-Fi to Ethernet) starts the series over and says
  so, and so does a tick more than 2 s late (the PC slept: pings in flight
  then time out without the router ever seeing them). The gap is the larger
  of the monotonic and the wall-clock difference, since Go's monotonic
  clock stops during suspend on Linux and macOS. Numbers cover the
  last 60 s of pings old enough to have their answer (sent more than 1 s
  ago): loss, median, p95, p99 (only from 100 replies), min, max, jitter
  (mean change between consecutive replies), spikes (replies ≥ 100 ms,
  roadmap L9) and the longest run of lost pings; plus one entry per second
  for the chart. Not loss: a router that answers no ping at all
  (`no_reply`; one that answered earlier in the series and then lost every
  ping is real loss, `on` with a message, and the sample is `stopped`), pings that can't be sent (`no_permission`: on Linux root,
  `CAP_NET_RAW` or `net.ipv4.ping_group_range`; `cant_send`), no router
  address (`no_gateway`, a VPN or point-to-point link), no route
  (`offline`). A rate-limiting router is told apart from Wi-Fi loss by the
  shape of the loss: over ≥ 10 whole seconds, ≥ 10% lost, loss in ≥ 90% of
  the seconds and the same number of replies (±1) every second, none
  without any. The pinger then drops to 2 Hz and starts over; still limited
  there, its loss is flagged `limited` and the verdict doesn't count it.
  The latest series (≥ 20 pings) is the verdict's `Evidence.Gateway`, with
  the link it ran on, and it stays after the pinger stops: router pings
  from another adapter or link kind are ignored, so Wi-Fi then Ethernet
  compares the two.
- **Bufferbloat test** (on demand, 20 s): 5 s idle, 5 s download, 5 s upload,
  5 s recovery; 10 Hz probes to an internet target and to the gateway, 1 s
  timeout (later = lost). The internet target is picked first (3 probes
  each, ≤ 2 s): the fastest answering of the user's relays (overlay probe;
  loopback and LAN relays skipped), else ICMP to 1.1.1.1, else a TCP
  handshake with the load server (its first IPv4 and first IPv6 address,
  so IPv6-only networks still get a target). Load: 6 parallel HTTP/1.1
  downloads (`GET /__down?bytes=25e6`) and 4 uploads (`POST /__up`,
  10 MB), one TCP connection each, capped at 750 MB down / 250 MB up per
  phase; a server that refuses every transfer (429, 403) counts as not
  loaded, even when upload bytes left before the refusal. The first 1 s of
  a loaded phase is not graded (TCP ramp-up). Increase = loaded p50 −
  idle p50 per direction; grade from the worse direction: A+ < 5 ms, A < 30,
  B < 60, C < 200, D < 400, else F. Half the pings lost under load counts as
  ≥ the timeout. A direction that couldn't be loaded, or no target, gives no
  grade (or a grade from the other direction) and a `note` saying why. Line
  rate per direction = max(adapter counters, the test's own bytes).
- **Passive detector** (1 Hz during a session): fires when the relay leg's
  RTT (`after.rtt_ms − after.server_ms`) is ≥ 20 ms above its baseline
  (minimum over 2 min of seconds when the line wasn't full) while non-game
  traffic (adapter bytes − the engine's `wire_bytes_*` − LAN bytes, below)
  is ≥ 70% of the line rate and ≥ 2 Mbit/s, for 3 of 5 seconds. Clears
  after 5 clean seconds. The line rate is the last test's; without one it is
  the most non-game traffic seen in the last 10 minutes (a sliding maximum,
  `PassiveConfig.PeakWindow`), so a LAN burst that couldn't be told apart
  stops hiding internet downloads 10 minutes after it ends, and
  `needs_test` asks the UI to suggest the test once (dismissable, since the
  test can't run during a boost). With no test and no traffic seen yet it
  isn't watching ("your connection's speed isn't known yet").
- **LAN split and top program** (`ConnWatch`, where `platform.Conns`
  works): each second, per-connection TCP byte deltas (`ID`: the socket
  cookie, so a reused port pair starts over; a connection new since the
  last reading counts in full, but one missing from a reading, such as an
  IPv6 dump that failed, keeps its last counters for 10 s so it doesn't
  come back as its whole lifetime; counters that go backwards count
  nothing).
  A connection counts only when its local address is one of the default
  interface's own (VPN tunnels, container bridges, loopback and this PC's
  own addresses carry no bytes over the adapter); its peer is LAN when
  private (RFC 1918, `fc00::/7`), link-local or inside one of the
  interface's on-link prefixes (`net.Interface.Addrs`, read again every
  10 s), else internet. Addresses are unmapped first, so dual-stack
  sockets' v4-mapped peers sort the same. LAN bytes/s are subtracted from
  the adapter's (UDP LAN traffic, which has no per-socket counters, still
  counts as other traffic), and while internet traffic is ≥ 1 Mbit/s the 32
  busiest connections are matched to processes and the top 3 programs
  passed on; the state's `top` is the biggest in the direction that fills
  the line, named only when it moves at least half of the other traffic
  there (UDP, QUIC downloads included, has no counters, so the busiest TCP
  program isn't always "most of it"). Where `Conns` reports `ErrUnsupported` (Windows, macOS) it is
  asked once; LAN traffic then counts as other traffic and no program is
  named (`lan_*_mbps` null).
- The app keeps the last result in `state.json` (`bloat`), refuses the test
  during a session (409 `session_active`) and stops a running test when a
  boost starts. **Analyze** and the startup route mapping started during a
  test wait for it (up to 30 s; the test takes about 22) before measuring:
  routes measured on a line the test fills look slow, and an analysis
  seeds the next boost's route ranking for a minute. When the test still
  loads the line after the wait, or a loaded phase (download or upload)
  overlaps the measurement, the result has `loaded: true`, the UI says so
  and measures again on the next visit, and it seeds no boost.
- **Route trace (MTR)** (on demand, 200 rounds at 1 Hz, about 3½ min):
  `icmp.PingTTL` sends a 64-byte echo with TTL 1 to 30 (WinMTR's defaults),
  one goroutine per TTL, staggered over half the interval, 2 s timeout.
  Windows: `IcmpSendEcho2Ex` / `Icmp6SendEcho2` with
  `IP_OPTION_INFORMATION.Ttl`, no admin rights; the reply status says who
  answered (`IP_SUCCESS` = the destination, `IP_TTL_EXPIRED_TRANSIT` /
  `IP_HOP_LIMIT_EXCEEDED` = a router, unreachable codes). Linux and macOS:
  a raw ICMP socket when the process may open one (root or `CAP_NET_RAW`),
  matching "time exceeded" and "unreachable" replies to the probe by the
  echo ID and sequence quoted inside them. Without it, no rights are
  needed: Linux uses a ping socket (`SOCK_DGRAM`, `IPPROTO_ICMP` or
  `IPPROTO_ICMPV6`; allowed when `net.ipv4.ping_group_range` covers the
  user's group, systemd's default) with `IP_RECVERR` / `IPV6_RECVERR`: the
  destination's echo reply arrives as a datagram, a router's answer on the
  socket's error queue (`MSG_ERRQUEUE`, `sock_extended_err` with the router
  in `SO_EE_OFFENDER`), read with `poll(2)` since Go's poller reports an
  `EPOLLERR`-only wakeup as an error. macOS uses a datagram ICMP socket,
  a raw socket underneath that any user may open, with the raw socket's
  matching (`icmp(4)`). A raw socket the OS won't open is not tried again;
  a send it refuses (a firewall rule's `EPERM`, a "prohibit" route's
  `EACCES`) is only that probe's answer and asks for no rights. When no
  socket can be opened the trace says what the system needs. TTLs past the
  one the destination answered at stop; silent trailing hops are left out.
  Per hop: sent, received, raw loss (as WinMTR counts it),
  best/avg/worst/last/stdev, every address that answered (load balancing),
  reverse DNS.
  **Persistence rule:** a hop's *persisting* loss is the lowest loss at it
  or any later hop up to the destination (`persist_pct`); loss starts at
  the first hop where it reaches the threshold (1 point, or 2 probes when
  fewer than 200 were sent); a hop that loses more than persists is
  `limited` (it rate-limits replies, as Linux routers do at about one per
  second per destination), and a rise seen at a limited hop is credited to
  the next hop whose own numbers match. The same rule on average delay
  (`persist_ms`) finds the hop that adds the most delay; a hop that only
  answers slowly is skipped. With no answer from the destination nothing
  is confirmed (`persist_pct: null`). **UDP mode** (relays only): the hops
  as above, plus a last row of overlay probes to the relay's own UDP port,
  which becomes the destination for the rule. Windows delivers no ICMP
  errors for UDP sockets to unprivileged programs, so the routers are found
  with ICMP.
- The app keeps the last trace in `state.json` (`trace`), refuses it during
  the bufferbloat test and the other way round (409 `bloat_running`,
  `trace_running`), allows it during a boost (about 2 kB/s of probes), and
  puts it in the diagnostics report with addresses cut to /24 and /48.
- **Verdict engine** (`verdict*.go`, roadmap §3.6): `Diagnose` turns
  `Evidence` (connection in use, Wi-Fi signal, gateway pings, the last
  bufferbloat test and trace, the passive detector, a running boost and
  the last route analysis; every field optional) into a `Diagnosis`: one
  `Check` per rule (`found` / `clear` / `unknown` with a summary and the
  measured facts) and the `Verdict` of the first rule that found its
  problem, with a confidence (high / medium / low), the segment it blames
  and whether a relay can help. Rules, in order:
  1. *Home / Wi-Fi*: router loss > 0.5% (at least 2 pings) or p99 > 15 ms
     (a p95 above 15 ms implies it), or a trace whose persisting loss starts
     at hop 1 or a private hop 2 (not one in 100.64.0.0/10: that is the
     ISP's carrier-grade NAT, RFC 6598). On Wi-Fi, RSSI < −70 dBm or 2.4 GHz makes
     it `wifi` (high); a strong 5/6 GHz signal makes it `home`; no signal
     reading caps it at medium. Slow replies with no loss drop a step
     (routers answer ping at low priority). A router that answers no ping
     at all is not loss.
  2. *Overloaded line*: grade C or worse, or the passive flag (high).
  3. *ISP route*: a reached trace whose persisting loss starts past the
     home network (destination-only loss is not the route's); or, from a
     boost, direct loss ≥ 2% while the relay leg loses < 1% and the relay
     reaches the server and its leg to the server isn't lossy. During a
     boost the advice is to keep it on. A UDP trace losing only at the relay's port gives
     `relay` (segment `lowpath`).
  4. *Game server*: the relay leg is clean (< 1% loss, < 10 ms jitter) and
     the relay's leg to the server loses ≥ 2% or jitters ≥ 10 ms (relays
     don't report that leg's loss yet), or, low confidence, during a boost
     direct loses ≥ 2% and the relay reports no time to the server (a hint:
     the relay may not be able to ping, and an ISP problem looks the same).
  5. *Already optimal*: direct RTT ≤ relay route + 2 ms and no lossier
     (≥ 20 samples each); medium while the two are measured differently
     (ICMP vs UDP probes), high once they are the same method.
  No rule found anything: `clean` (high with all four problem checks
  clear, medium with two or three, low with one) or `unknown`, plus `next`
  steps for the unmeasured checks. Evidence older than 1 h drops a step and
  older than 24 h is ignored; a bufferbloat test or route trace from another
  adapter or link kind is ignored (traces record the connection they ran
  on). With no default route at all (`ErrNoRoute`) the verdict is
  `offline` (high), ahead of every rule. Router pings come from the
  gateway pinger when it has a series on this connection, else from the
  bufferbloat test's idle phase.
  **Segments** (`segments.go`): every diagnosis carries the route part by
  part, `home`, `isp`, `lowpath`, `server`, each `good` / `warn` / `bad` /
  `unknown` / `off` (no relay in use) with its RTT and loss (null when not
  measured), what measured it and a summary, and `blamed` on the verdict's
  segment. Home: router pings (median, loss; loss null when the router
  limits replies), `bad` when the home or line check found its problem,
  `warn` for spikes without loss or, on Wi-Fi, clean pings over a weak or
  crowded signal (the home check stays clear). ISP: a route trace on this connection
  (time from this PC to the destination; the loss the ISP check cites when
  loss starts past home, else what persists from the first hop past home,
  null when loss starts at home),
  else the bufferbloat test's idle pings to its internet target; status
  from the ISP check. Lowpath: the relay leg of the boost or route
  analysis. Game server: the relay's own leg to the server, else the direct
  ping; status from the server check. Offline, Home is `bad` and blamed
  with no numbers (router pings from before say nothing about now). The app builds the evidence from what it stored
  (the trace already redacted) and measures nothing itself, so
  `GET /api/diag/verdict` answers at once; `GET /api/diag/verdict/report`
  is `DiagnosisReport.Text()` with the redacted location, for sharing.

## Background service (dev mode) — `cmd/lowpathsvc`, `app.Frontend`

The M7 split between an elevated service and an unelevated window, in its
minimal form (#6): so a remote tester never has to click a UAC prompt after
the one-time install, a reboot included.

```
Lowpath.exe (user, unelevated)                 LowpathSvc = lowpathsvc.exe (LocalSystem)
  WebView2 window ── loopback HTTP ──▶ app.Frontend ── \\.\pipe\lowpath ──▶ app.Server.ServiceHandler()
  (per-launch session cookie, guard)   (strips the cookie,       (engine, capture, catalog,
                                        503 when the service      diagnostics; the same JSON
                                        doesn't answer)           API as today)
```

- **Install** (`lowpathsvc install`): unelevated, it relaunches itself
  through UAC once (`Privileges.Relaunch`, `-import <this user's data
  folder> -pause`). Elevated, it copies itself to `<Program
  Files>\Lowpath\lowpathsvc.exe` (a service running as SYSTEM from a
  user-writable folder would let any program replace it, MITRE T1574.010),
  makes `%ProgramData%\Lowpath` SYSTEM- and Administrators-only (owner
  Administrators, protected DACL `D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`,
  set in the same `CreateDirectory` call that makes it, so it never exists
  with ProgramData's inherited "Users may create files and folders"; a
  folder already there is kept only when SYSTEM or Administrators own it
  and its protected DACL allows nobody else, and anything else, such as a
  folder a user made first, one that inherited ProgramData's access list, a
  file or a link, is moved aside to `Lowpath.untrusted-<time>`), writes the user's `state.json` into it if it
  has none (relays, keys, settings, custom games), and creates or updates
  the service: automatic start, `LocalSystem`, unrestricted service SID,
  restart after 2 s, 5 s and 30 s on failure (also when `run` returns an
  error), and the DACL
  `D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWRPLOCRRC;;;IU)`:
  the default plus `SERVICE_START` for Interactive Users, never stop or
  reconfigure. Then it starts the service. `lowpathsvc uninstall` stops and
  deletes it and keeps the data folder; `lowpathsvc status` needs no rights.
- **The service** is started by the service manager with `-data
  %ProgramData%\Lowpath`. Before it opens anything there, it secures that
  folder the same way (`ServiceManager.SecureDataDir`), on every start: a
  data folder deleted since the install would otherwise come back with
  ProgramData's access list, and a user could plant a junction where this
  SYSTEM process writes its log and caches. If that fails, it stops before
  serving, and the service manager retries. It takes the pipe first (failing fast if another
  process holds it), builds the same `app.Server` as the window would
  (`internal/shell.Build`, `Config.InService`), and serves
  `Server.ServiceHandler()`: the API without the session check, since the
  pipe's access list is the gate. A stop or shutdown cancels the run's
  context: the session stops first (capture closed, the game direct), then
  the HTTP server, within the 15 s stop hint. The capture marker, crash
  log and fail-open work as in the window (Capture → Fail-open), so a
  killed service's game goes direct within a second, the service manager
  restarts it, and the window shows "Your last boost was cut short".
- **The pipe**: `D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;OW)(A;;0x120083;;;IU)`.
  Interactive Users (signed in at the PC or over Remote Desktop, not
  services or network logons) get read, write and read attributes, not
  `GENERIC_WRITE`, which includes `FILE_CREATE_PIPE_INSTANCE`: a user who
  could add an instance could answer the window in the service's place.
  The first instance is created with `FILE_CREATE`, so the service fails
  instead of joining a pipe someone made first, and remote clients are
  rejected. The window checks the other end with
  `GetNamedPipeServerProcessId` against the service's PID from the service
  manager, and refuses anything else (`ErrNotService`).
- **The window** (`cmd/lowpath`): after binding its port, unless `-demo`
  or `-no-service`, it asks the service manager. Not installed: as before
  (in-process engine, UAC prompt when route mode needs it). Stopped: it
  starts the service and waits up to 20 s. Then it checks `GET
  /api/version` through the pipe; when the service answers, it serves the
  UI with `app.Frontend` and asks for no rights at all. A service that
  doesn't answer is logged and the window runs the engine itself.
  `-service-pipe NAME` talks to a service run by hand (`lowpathsvc run
  -pipe NAME`, no PID check) and fails if it doesn't answer; the end-to-end
  test uses it. On Linux and macOS there is no service manager yet
  (`ErrUnsupported`), so the window checks the socket once: a service
  started by hand as root (`lowpathsvc run`) is used, and nothing listening,
  the usual case, costs no wait. Only after this step does the window ask
  for rights (UAC, polkit or the macOS administrator dialog, see Desktop
  shell). `lowpathsvc install` and `uninstall` say there that they aren't
  available yet, without a prompt: polkit gives the program file network
  capabilities and restarts it as the same user, which would never make
  the installer root.
- **Frontend**: a reverse proxy over `ServiceAPI.Dial` (3 s dial timeout, no
  environment proxy, Server-Sent Events flushed at once). `/api/session`
  and `/api/version` are answered locally, so a second launch finds the
  window while the service restarts. A request the service can't answer
  gets 503 `service_unavailable`; the UI's live stream drops, it shows
  "Lost connection to the Lowpath service. Reconnecting…", and reconnects
  when the service is back. Closing the window asks the service to stop
  the boost (`POST /api/stop`), as it stops when the engine runs in the
  window; the service keeps running for the next launch.

- **Wi-Fi** (`wifi*.go`, roadmap L9 and §3.6's Wi-Fi row). Windows uses
  the Native Wifi API (`wlanapi.dll`, loaded lazily; no admin rights).
  `Link` maps the default route's interface index to the adapter's GUID
  (`GetIfEntry2Ex`), then reads `wlan_intf_opcode_realtime_connection_quality`
  (PHY, link quality, Rx/Tx rate and per link the center frequency, width
  and RSSI; the strongest link is the one judged on Wi-Fi 7 multi-link) and
  `wlan_intf_opcode_rssi`. Both are location-free: since Windows 11 24H2
  `current_connection` and `WlanGetNetworkBssList` return
  `ERROR_ACCESS_DENIED` without location consent and the first call shows
  Windows' location prompt, so `Link` falls back to `current_connection` only on builds before
  the rule (below 25976, read with `RtlGetVersion`), with `channel_number`
  for the channel; from the rule on, a failed realtime query leaves only
  `channel_number` and `rssi`, so a background poll never shows the prompt. `Survey` is only called
  when the user presses *Check channel*: it reads the connected BSSID and
  the scan cache (no `WlanScan`), parses the AP's BSS Load element (ID 11:
  station count, channel utilization /255, admission capacity) and counts
  the other networks on its channel (and the overlapping ones on 2.4 GHz).
  `Tune` sets `background_scan_enabled=FALSE` and
  `media_streaming_mode=TRUE` on its own handle; the Wi-Fi service keeps a
  setting while any client asks for it and resets both on a disconnect
  (both documented), which is why `Refresh` sets them again; that it also
  drops a client's request when the handle closes (so a crash reverts it)
  is observed behaviour, not documented, and is part of the maintainer's
  real Wi-Fi check. The structures are decoded from
  copied bytes with every 64-bit SDK offset written out (`wifi_native.go`),
  so their layouts are tested on every OS. Units the docs contradict are
  decided by size: rates under 1000 are Mbit/s (no Wi-Fi rate is below 1
  Mbit/s), frequencies over 100000 are kHz. Linux reads the signal from
  `/proc/net/wireless` and `operstate` (band and rates need nl80211);
  macOS has no reader yet. Errors: `ErrNoWiFi`, `ErrWiFiDisconnected`,
  `ErrLocationDenied`, and one matching both `ErrUnsupported`s. SSIDs and
  BSSIDs are never kept or shown: they can locate a home.
- In the app (`internal/app/wifi.go`) every Wi-Fi call runs off the
  request with a time limit (3 s, the survey 8 s; one read at a time), and
  readings are shared for 2 s. A boost over Wi-Fi with Settings
  `wifi_tuning` on (default) starts a tuner: `Tune` off the boost's path,
  `Refresh` every 10 s, `Close` on stop (a `Tune` that answers after its
  time limit is closed when it does; one that fails because the Wi-Fi is
  reconnecting is tried again every 10 s). The AP's load joins the verdict
  when its primary channel lies inside the link's channel (`OnChannel`:
  the link may give the center of a 40 to 320 MHz channel). The verdict gets `Evidence.WiFi` from
  a reading of the adapter that carries the default route (≤ 30 s old) and
  the AP's channel load from a survey of the same channel (≤ 15 min old):
  a channel the AP reports busy more than 60% of the time counts as weak,
  like RSSI < −70 dBm or 2.4 GHz.

## App, desktop shell, build

- `cmd/lowpath` replaces `cmd/lowpathd`. Flags: `-addr 127.0.0.1:7878`,
  `-data`, `-demo`, `-relays file.json` (optional import), `-headless` (no
  window), `-open` (browser instead of window), `-no-elevate`.
- Elevation: bind the port first (if another copy serves it, focus that one
  and exit, no UAC prompt); then, if `Platform.ElevationHelps()` (the
  system can prompt, the process isn't elevated, and capture's only problem
  is `ErrNeedAdmin`: a prompt can't fix a missing driver) and not
  `-no-elevate`, `Privileges.Relaunch` (on Windows `runas` through
  ShellExecuteW) passing `-wait-pid <self>`; on UAC
  cancel keep running unelevated (route mode shows "needs admin").
  `POST /api/elevate` does the same on demand; the child waits for the parent
  to exit before binding.
- Window: `github.com/jchv/go-webview2` (pure Go), title "Lowpath",
  1100×720, min 920×600, icon from resources. Closing the window shuts down
  cleanly (stop session → capture closed → networking restored). Logs go to
  `<data>\lowpath.log` and stderr.
- Resources: app icon + manifest (asInvoker, DPI aware) via `go-winres` →
  `cmd/lowpath/rsrc_windows_amd64.syso`.
- WinDivert files extracted to the first of `Paths.DriverDirs` that works:
  `<Program Files>\Lowpath\driver`, the folder resolved with `KnownFolderPath(FOLDERID_ProgramFiles)` (not the
  environment). Fallback `<exe dir>\driver` only when not elevated: an
  elevated process never loads the DLL from a user-writable folder.
- Store additions (state.json): relays, custom games, per-game last servers,
  settings `capture_mode` ("route"|"proxy", default route on Windows) and
  `loopback_relay` (bool, default false).
- Session in route mode: start engine (capture mode) + capture with the
  game's processes; Exclude = all relay endpoints; wire `capture.OnPacket →
  engine.Send`, `engine.Deliver → capture.Inject`. Record primary servers per
  game every few seconds. Stop tears down capture first, then engine.
- `build.ps1`: npm ci/build → go-winres → `dist\Lowpath.exe` (`-H windowsgui`),
  `dist\lowpathsvc.exe`, `dist\lowpath-linux-amd64` and `-arm64`,
  `dist\Lowpath-macos.zip`, `dist\lpcheck.exe`, `dist\relay-linux-amd64`,
  `dist\relay-linux-arm64`, copy `deploy\`. Plus `go vet` + `go test`.

### HTTP API

Bootstrap adds:
```json
"platform": {"os": "windows", "admin": true, "can_elevate": false,
             "capture": {"backend": "divert", "available": true, "reason": ""}},
"relays": [RelayView]
```
`can_elevate` is true only when `POST /api/elevate` is wired, the process
isn't elevated and capture reports `ErrNeedAdmin`, so the banner never offers
a restart that can't help.
`RelayView = {id, label, region, continent, addr, egress, has_key, builtin}`
(the loopback relay appears with `builtin: true` when the setting is on).

Settings adds `"capture_mode": "route" | "proxy"` and `"loopback_relay": bool`.

Game view adds `"custom": bool` and keeps `"processes": string[]`.

| Method | Path | Body | Response |
|---|---|---|---|
| GET | /api/relays | | `{relays: RelayView[]}` |
| POST | /api/relays | `{label, region, continent, addr, key, egress}` | `RelayView` (addr may be host:port; resolved on save) |
| DELETE | /api/relays/{id} | | `{ok: true}` |
| POST | /api/relays/test | `{id}` or `{addr, key}` | `{ok, rtt_ms, loss_pct, message}` |
| GET | /api/processes | | `{processes: [{pid, name, udp_ports}]}` (only processes with UDP sockets) |
| POST | /api/games/custom | `{name, process}` | `Game` (id `custom-<slug>`) |
| DELETE | /api/games/custom/{id} | | `{ok: true}` |
| POST | /api/elevate | | `{ok: true}` then the app restarts elevated |
| GET | /api/location[?refresh=1] | | `{state, message, at, ipv4, ipv6, ipv6_note, retry_after_s}`; each address `{ip, source, asn, asns, holder, as_name, isp, prefix, country, city, partial, lookup_error}` or null. 504 `location_timeout` |
| GET | /api/conflicts[?fresh=1] | | `{at, conflicts: [{id, name, kind: "booster"\|"packet_tool"\|"packet_filter"\|"vpn", level: "block"\|"warn"\|"info", found, action, why}], unchecked}`, worst first; `fresh=1` scans again (waits at most 3 s) |
| GET | /api/games/{id}/servers | | `ServerList` (below); starts a download/ping round when due |
| POST | /api/games/{id}/servers/ping | | `ServerList`; pings every POP again now |

`ServerList = {source: "valve_sdr"|"", app_id, state: "unsupported"|"loading"|"ready"|"error",
message, revision, fetched_at, stale, pinging, pinged_at, no_relay, pops: POPView[]}`,
`POPView = {id, city, country, desc, lat, lon, geo_fix: ""|"swapped"|"corrected"|"unknown",
relays, ping_ms|null, loss_pct|null, sent, received, note, pinged_at}`. Rows
come measured first (by ping), then not yet measured, then no reply. The UI
polls while `state` is `loading` or `pinging` is true.
| GET | /api/diag/bloat | | `{running, progress: null \| {phase, elapsed_s, total_s, last_ms, load_mbps, target}, result: null \| BloatResult, error?}` |
| POST | /api/diag/bloat | | 202 + the same; 409 `bloat_running` or `session_active` |
| DELETE | /api/diag/bloat | | stops a running test; the same view |
| GET | /api/diag/trace | | `{running, progress: null \| TraceResult, result: null \| TraceResult, error?, targets: [{id, label, addr, udp, kind}], defaults: {count, interval_s}}` |
| POST | /api/diag/trace | `{target_id}` or `{host}`, `mode: "icmp"\|"udp"` | 202 + the same; 400 `bad_target`; 409 `trace_running` or `bloat_running` |

`target_id` is one of the `targets` (`relay:<id>`, `server:<game>`,
`cloudflare`) or a target a game page names, which isn't in that list:
`pop:<game>:<POP>`, a Valve POP looked up in the game's server list
(`ServerLists.TraceTarget`; the address and the name are the list's), or
`current:<game>:<IP>`, the server the game's current-server card showed
(its `server.trace.id`). That IP is traced only when Lowpath knows it as
one of the game's servers itself (in the session carrying the game,
learned from the game's traffic, or saved); otherwise 400 `bad_target`, so
the address in the id is never taken on trust. Both are traced over ICMP
(UDP mode needs a relay) and named `Valve <city> (<id>)` or `<game>
server`. With `target_id` set, `host` is ignored.
| DELETE | /api/diag/trace | | stops a running trace and keeps what it measured; the same view |
| GET | /api/diag/trace/report | | the last trace as a text table (`lowpath-route-trace.txt`); 404 `no_trace` |
| GET | /api/diag/gateway | | `GatewayView{state: "idle"\|"measuring"\|"on"\|"paused"\|"no_gateway"\|"offline"\|"no_reply"\|"no_permission"\|"cant_send"\|"unsupported", message, note, running, rate_hz, gateway, interface, link, since, stats: null \| {window_s, sent, lost, loss_pct, p50_ms, p95_ms, p99_ms, min_ms, max_ms, jitter_ms, spikes, max_loss_run, limited}, series: [{t, sent, lost, p50_ms, max_ms}]}`; asking keeps the pinger running for 15 s |
| GET | /api/diag/verdict | | `Diagnosis{at, verdict: {id: "wifi"\|"home"\|"line"\|"isp"\|"relay"\|"server"\|"optimal"\|"clean"\|"unknown"\|"offline", segment, title, detail, advice, confidence: "high"\|"medium"\|"low", lowpath_helps, facts}, checks: [{rule, name, status: "found"\|"clear"\|"unknown", summary, facts}], link, interface, next: [{id: "bloat"\|"trace"\|"measure", text}], segments: [{id: "home"\|"isp"\|"lowpath"\|"server", name, status: "good"\|"warn"\|"bad"\|"unknown"\|"off", rtt_ms, loss_pct, source, summary, blamed}]}`; measures nothing, answers at once |
| GET | /api/diag/verdict/report | | the diagnosis as text (`lowpath-diagnosis.txt`), addresses cut to /24 and /48, routers' host names left out |
| GET | /api/diag/wifi | | `{at, state: "ok"\|"no_wifi"\|"disconnected"\|"unsupported"\|"error", message, link: null \| WiFiLink{interface, adapter, rssi_dbm, quality_pct, band, channel, freq_mhz, width_mhz, standard, generation, tx_mbps, rx_mbps, mlo, links, source, notes}, in_use, route, survey: null \| {state, message, result: WiFiSurvey{load: null \| {stations, busy_pct, admission_capacity}, load_note, networks, same_channel, overlapping, loudest_neighbor_dbm, freq_mhz}, at}, tuning: null \| {state: "applying"\|"on"\|"partial"\|"failed"\|"off", scan_paused, streaming, message, notes}}`; never an SSID or BSSID |
| POST | /api/diag/wifi/survey | | reads the scan cache now (may show Windows' location prompt; `survey.state` `location` when refused); the same view |

Live adds `"wifi": null | {state, scan_paused, streaming, message, notes}`
(the boost's Wi-Fi scan pause), `"capture": null | {"mode": "route", "captured", "passed",
"injected", "errors", "game_pids": number[], "last_error": string}` and,
during a session, `"line": PassiveState` (`{active, direction, since,
watching, reason, rtt_ms, baseline_ms, other_down_mbps, other_up_mbps,
line_down_mbps, line_up_mbps, line_source: "test"|"peak", needs_test,
lan_down_mbps, lan_up_mbps, top: {name, down_mbps, up_mbps}}`). The
analysis (`POST /api/games/{id}/analyze`) and the mapping (`POST
/api/mapping`) add `loaded` (see the bufferbloat test). The snapshot adds
`wire_bytes_up` / `wire_bytes_down`. `"failsafe": null | {at, kind:
"stopped"|"recovered", game_id, game, message, detail}` is the last boost
that ended without the user asking (see Capture → Fail-open), until the
next Boost or `DELETE /api/failsafe` (Dismiss), which returns the live view.
`"conflicts": null | Report` is the last conflict scan (as `GET
/api/conflicts`). Session adds `"capture_mode"`. Apply takes
`"ignore_conflicts": bool`.

New error kinds: `needs_admin` (409), `no_relays` (409), `conflict` (409, with
`conflicts`: the programs to close first), `capture_failed` (500, with
`conflicts` when one is running),
`unsupported` (501: route mode, the process list or the restart on a system
without that part yet), `unauthorized` (401), `service_unavailable` (503,
from the window in front of the background service when the service
doesn't answer, or isn't the installed one).

The platform view adds `"service": {"state": "in_use" | "running" |
"stopped" | "not_installed" | "unsupported" | "unknown", "message"?}`:
`in_use` when this API is the background service's, the others from
`ServiceManager.State` in a window that runs its own engine.

**Session.** Every `/api` request except the two below needs the
`lowpath_session` cookie (HttpOnly, SameSite=Strict, no expiry), a random
secret made at each launch; otherwise 401 `unauthorized`. The app opens its
window (or browser, with `-open`) at `app.Server.LaunchPath()`; `-headless`
prints that URL to stderr only, never to the log.

| Method | Path | Response |
|---|---|---|
| GET | /api/session?t=<one-time token> | 303 to `/` with the cookie; 403 `bad_launch_token` once used |
| GET | /api/version | `{version}`: how a second launch finds a running copy |

## UI

- Settings → **Relays** tab: list (label, addr, region, key yes/no, latency
  from Test), Add form (label, address, key, region, continent, "forwards to
  egress" select), Delete, Test, "Use loopback test relay" toggle with an
  explanation, and a short "Deploy your own relay" help with the
  `deploy-relay.ps1` command.
- Settings → **Diagnostics** (`Diagnostics.tsx`): the verdict, with the
  route as four segments under it (Home, ISP, Lowpath relay, Game server:
  status, RTT and loss or "—", the summary and what measured it; the blamed
  one outlined), then **Router pings** (polls `/api/diag/gateway` every
  1 s, which keeps the pinger going): median, 99% (95% before 100 replies),
  loss with the longest run, spikes, jitter, and a one-minute chart (one bar
  per second up to the slowest reply on a square-root scale to 100 ms, the
  median as a tick, a red cap on seconds with loss); "—" and the reason
  when there are no numbers; then the bufferbloat test and the route trace.
- Settings → Network: **Your connection** ("<city>, <country> · <ISP>
  (AS<n>)", public IPv4 and IPv6, prefix, Refresh; "—" and the reason when
  unknown), looked up when the pane opens. Then capture mode (Route —
  recommended / Proxy).
- No relays → game panel shows an onboarding card (add a relay / enable the
  loopback test relay) instead of a broken Apply.
- Route mode without admin → banner with **Restart as administrator**
  (`POST /api/elevate`), and, when the service isn't installed, the
  one-time `lowpathsvc install` instead.
- Settings → Network: **Background service** row: In use, Not used
  (`-demo`, or the window's own reason: `-no-service`, the service isn't
  answering, isn't the installed process, or wouldn't start, from
  `platform.service.message`), Stopped, Not installed (with the install
  command) or "—" with the service manager's error; hidden where the OS has
  no service yet.
- `live.conflicts` → a banner above every page: running ones in red
  (`block`) or amber (`warn`), "<name> is running." + the action + a
  **Why?** that unfolds the explanation and the evidence; installed-only
  ones as a quiet note that can be dismissed until the list changes. A
  refused Boost says so under the button with **Boost anyway**; it goes
  once the program is closed. Settings → Network: **Other network
  software** lists everything found, what couldn't be checked, and
  **Check again**.
- Settings → Diagnostics: **Wi-Fi link** (polled every 3 s): the RSSI in a
  coloured box (≥ −70 dBm good, below weak, below −80 very weak), channel,
  band and width, link rate, adapter, standard and frequency, each "—"
  when not reported, with the reader's notes; **Check channel** reads the
  AP's load and its neighbours (or says why not, e.g. location access);
  the scan pause's state during a boost. Settings → Optimization: **Pause
  Wi-Fi scans while boosting** (`wifi_tuning`). The boost's facts row
  shows "Wi-Fi scans: Paused".
- Optimizing in route mode: "Waiting for game traffic — launch the game now"
  until packets flow; then the **Game servers** list (addr, primary, up/down
  packets) and capture counters. Proxy mode keeps the existing
  "point your game at 127.0.0.1:port" hint.
- Before/after strip: `before_known=false` → "Server ignores ping"; after
  without server leg → "to relay" suffix.
- Library: **Add game** → modal listing running processes with UDP sockets
  (from `/api/processes`), name field, add; custom games get a delete action.
- Demo-only controls (Network lab) only when `demo` is true.
- Every game: a **Current server** card (polls every 2 s): city and
  country (struck through with the reason when the ping rules it out), the
  check's note, address and protocol, AS and ISP, prefix, and ping, jitter
  and loss with "—" and the reason when unknown; "Live" or "Last time"; the
  other servers the game talks to; why the flow watch is off when it is.
  **Trace this server** (when `server.trace` is set) opens Settings →
  Diagnostics with exactly that server picked (`server.trace.id`, shown as
  "<game> server · <IP> (live|last time)") and the keyboard on Start
  trace; the trace starts only when pressed. The request is picked once:
  App keeps it, marked applied, until Settings closes, so a tab switch or
  a trace ending doesn't pick it (or take the keyboard) again. While a
  trace runs it is picked for the next one and the keyboard stays put.
- `live.failsafe` (no session running) → a banner above the page: "Boost
  stopped to keep your game connected" or "Your last boost was cut short",
  the service's message and detail, and a Dismiss button that hides it
  at once and calls `DELETE /api/failsafe`, so it stays dismissed after a
  reload and in other windows.
- Valve games (`discovery` has `sdr`): a **Valve servers** card on the game
  page, with or without relays, lists the POPs with city, id, country,
  direct ping and loss (six rows, "Show all"), "—" and the reason when a POP
  doesn't answer, a "Ping again" button ("Try again" when the download
  failed), and when the list was fetched. Each row has a **Trace the
  route** button (`pop:<game>:<POP>`, opened like Trace this server). The
  card polls every 1.2 s while a download or ping round runs, every 10 s
  after a failed download (so the service's retry happens), and every 60 s
  otherwise (hourly refresh, 5-minute re-ping).

## Verification

- `go vet ./...`, `go test ./...`, `GOOS=linux go build ./cmd/relay`,
  `npm run build`.
- Non-admin, real internet: engine (capture mode, fake capture) + loopback
  egress tunnels a STUN request to Google and gets the reply
  (`$env:LOWPATH_INTERNET=1; go test -run TestInternet ./internal/engine ./internal/relay`).
- `divert.CompileFilter` accepts the generated filter; `divert.Open` without
  admin returns `ErrNeedAdmin`.
- Admin (needs one UAC click): Lowpath.exe → loopback relay → custom game
  `lpcheck.exe` → Apply → `lpcheck.exe` shows replies with capture counters
  rising in the UI.
- Linux, as root (WSL2 works): `go test -run TestTUNRouting -v ./internal/capture`
  runs the TUN backend in network namespaces of its own; with
  `LOWPATH_LPCHECK=<linux lpcheck>` it also runs the lpcheck acceptance test.
- Background service, once as administrator: `dist\lowpathsvc.exe install`
  (one UAC prompt), reboot, open Lowpath: no prompt, Settings → Network
  says the service is in use, Boost in route mode works. `taskkill /F /FI
  "SERVICES eq LowpathSvc"` mid-boost: the game keeps playing direct, the
  window shows the lost connection, the service is back within seconds and
  the window says the boost was cut short. Unelevated, the end-to-end test
  plays the same split with `lowpathsvc run` on a pipe of its own.

## Known limitations

UDP over IPv4 only (TCP/IPv6 go direct), on Windows and Linux. On Linux,
another program's socket that reuses a port the game just closed can go
through Lowpath for up to a second, and the reverse (a new game socket on a
port another program just closed) goes direct for as long. The conflict detector knows the
boosters by name: a renamed or new one is missed until it is added to
`internal/compat/products.go`. Some anti-cheats (Vanguard, FACEIT)
may refuse to run alongside the WinDivert driver. Unsigned exe → SmartScreen
warning. Real benefit needs relays on well-peered servers near the game's
datacenter; the loopback relay only proves the pipeline.

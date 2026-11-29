package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGranadoClientsAndTCPBoundary(t *testing.T) {
	for _, client := range []struct {
		name, exe string
	}{
		{"chuangtian", `C:\Games\卓越之剑\bin\ge.exe`},
		{"steam-sea", `C:\Steam\steamapps\common\Granado Espada For SEA\release\ge.exe`},
	} {
		t.Run(client.name, func(t *testing.T) {
			fp := newFake(t)
			fp.Games.SetRunning("GE.EXE")
			fp.Games.SetExe("ge.exe", client.exe)
			if client.name == "steam-sea" {
				lib := t.TempDir()
				if err := os.Mkdir(filepath.Join(lib, "Granado Espada For SEA"), 0o700); err != nil {
					t.Fatal(err)
				}
				fp.Games.SetSteam([]string{lib}, nil)
			}
			ts, srv := newRealServer(t, fp)
			srv.scanRunning()
			srv.scanInstalled()
			if code := call(t, ts, "PUT", "/api/settings", `{"capture_mode":"route","loopback_relay":true}`, nil); code != 200 {
				t.Fatalf("configure loopback relay: %d", code)
			}
			var b struct {
				Games []gameView `json:"games"`
			}
			call(t, ts, "GET", "/api/bootstrap", "", &b)
			i := slices.IndexFunc(b.Games, func(g gameView) bool { return g.ID == "granado-espada" })
			if i < 0 {
				t.Fatal("Granado Espada is missing from the game library")
			}
			g := b.Games[i]
			if !g.Running || g.Routable || g.Transport != "tcp" || g.SteamApp != 663090 || !slices.Contains(g.Aliases, "卓越之剑") {
				t.Fatalf("incorrect Granado profile: %+v", g)
			}
			if client.name == "steam-sea" && !g.Installed {
				t.Error("Steam SEA installation was not detected")
			}
			code, body := do(t, ts, "POST", "/api/apply", `{"game_id":"granado-espada","mode":"smart"}`, csrf)
			if code != 409 || !strings.Contains(body, `"unsupported_transport"`) {
				t.Fatalf("TCP-only game should explain the unsupported transport: %d %s", code, body)
			}
			if fp.Capture.Last() != nil {
				t.Error("TCP-only profile must not start UDP capture")
			}
		})
	}
}

func TestGranadoDemoStillRunsSimulatedTraffic(t *testing.T) {
	ts, _ := newDemoServer(t)
	code, body := do(t, ts, "POST", "/api/apply", `{"game_id":"granado-espada","mode":"smart"}`, csrf)
	if code != 200 || !strings.Contains(body, `"granado-espada"`) {
		t.Fatalf("the demo should remain available: %d %s", code, body)
	}
}

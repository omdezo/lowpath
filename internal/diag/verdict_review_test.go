package diag

import (
	"strings"
	"testing"
)

// A trace taken on Wi-Fi says nothing about the cable plugged in since:
// the field test of #14 (Diagnostics on Wi-Fi, then on Ethernet).
func TestVerdictTraceOnAnotherConnection(t *testing.T) {
	tr := traceWith(8, 1, 5) // loss from the router on
	tr.Interface, tr.Link = "WLAN", LinkWiFi
	d := diagnose(Evidence{Link: wifiLink(), Trace: tr})
	if d.Verdict.ID != VerdictWiFi {
		t.Fatalf("on the trace's own Wi-Fi: verdict %s, want %s", d.Verdict.ID, VerdictWiFi)
	}
	d = diagnose(Evidence{Link: cableLink(), Trace: tr})
	if d.Verdict.ID == VerdictHome || d.Verdict.ID == VerdictWiFi {
		t.Fatalf("on a cable, a Wi-Fi trace still blames the home network: %s %v", d.Verdict.Title, d.Verdict.Facts)
	}
	c := check(t, d, ruleISP)
	if c.Status != CheckUnknown || !strings.Contains(c.Summary, "ran on Wi-Fi (WLAN)") {
		t.Errorf("isp = %s %q", c.Status, c.Summary)
	}
	// A trace saved before traces recorded their connection is still used.
	tr.Interface, tr.Link = "", ""
	if d = diagnose(Evidence{Link: cableLink(), Trace: tr}); d.Verdict.ID != VerdictHome {
		t.Errorf("trace without a connection: verdict %s, want %s", d.Verdict.ID, VerdictHome)
	}
}

func TestVerdictOffline(t *testing.T) {
	ev := Evidence{Offline: true, Bloat: bloatOn(wifiLink(), 0, "A", 50, 0, 3), Trace: traceWith(8, 0, 0)}
	d := diagnose(ev)
	wantVerdict(t, d, VerdictOffline, ConfidenceHigh)
	if len(d.Checks) != 5 {
		t.Errorf("checks = %d, want the 5 rows from the earlier tests", len(d.Checks))
	}
	if len(d.Next) != 0 {
		t.Errorf("offline, no test can run, yet next = %+v", d.Next)
	}
	if d.Verdict.LowpathHelps {
		t.Error("a relay can't help an offline PC")
	}
}

// Hop 2 in the shared address space is the ISP's carrier-grade NAT
// (RFC 6598), not a second router at home.
func TestVerdictCGNATHopIsTheISP(t *testing.T) {
	tr := traceWith(8, 2, 5)
	tr.Hops[1].Addr, tr.Hops[1].Private = "100.64.12.0", true
	d := diagnose(Evidence{Link: cableLink(), Trace: tr})
	wantVerdict(t, d, VerdictISP, ConfidenceHigh)

	// A private second hop outside it is still a router at home.
	tr.Hops[1].Addr = "192.168.0.0"
	d = diagnose(Evidence{Link: cableLink(), Trace: tr})
	if d.Verdict.ID != VerdictHome {
		t.Errorf("192.168.0.x at hop 2: verdict %s, want %s", d.Verdict.ID, VerdictHome)
	}
}

func TestTraceHopInHome(t *testing.T) {
	for _, tc := range []struct {
		h    TraceHop
		want bool
	}{
		{TraceHop{TTL: 1, Addr: "100.64.0.1", Private: true}, true},
		{TraceHop{TTL: 2, Addr: "10.0.0.1", Private: true}, true},
		{TraceHop{TTL: 2, Addr: "100.100.0.0", Private: true}, false},
		{TraceHop{TTL: 2, Addr: "198.51.100.1"}, false},
		{TraceHop{TTL: 3, Addr: "192.168.2.1", Private: true}, false},
		{TraceHop{TTL: 0, Addr: "192.168.2.1", Private: true}, false},
	} {
		if got := tc.h.inHome(); got != tc.want {
			t.Errorf("%+v: inHome = %v, want %v", tc.h, got, tc.want)
		}
	}
}

func TestVerdictISPAdviceDuringBoost(t *testing.T) {
	p := boostPath(PathStats{RTTMS: 40, LossPct: 6, JitterMS: 4, Samples: 50}, PathStats{RTTMS: 12, JitterMS: 1, Samples: 50}, ptr(25.0))
	d := diagnose(Evidence{Link: cableLink(), Boost: p})
	wantVerdict(t, d, VerdictISP, ConfidenceMedium)
	if !strings.Contains(d.Verdict.Advice, "Keep the boost on") {
		t.Errorf("advice during a boost: %q", d.Verdict.Advice)
	}
	for _, n := range d.Next {
		if strings.Contains(n.Text, "Boost the game") {
			t.Errorf("next step during a boost: %q", n.Text)
		}
	}
	// A trace's ISP verdict while boosting: the same.
	d = diagnose(Evidence{Link: cableLink(), Trace: traceWith(8, 4, 5), Boost: boostPath(PathStats{Samples: 5}, PathStats{Samples: 5}, nil)})
	wantVerdict(t, d, VerdictISP, ConfidenceHigh)
	if !strings.Contains(d.Verdict.Advice, "Keep the boost on") {
		t.Errorf("trace advice during a boost: %q", d.Verdict.Advice)
	}
	// Without a boost: start one.
	d = diagnose(Evidence{Link: cableLink(), Trace: traceWith(8, 4, 5)})
	if !strings.Contains(d.Verdict.Advice, "Boost the game") {
		t.Errorf("advice without a boost: %q", d.Verdict.Advice)
	}
}

// Direct lossy, relay leg clean, relay->server lossy: the loss is at the
// server's end both routes share, so it is not the ISP's route.
func TestVerdictLossyServerLegIsNotTheISP(t *testing.T) {
	p := boostPath(PathStats{RTTMS: 40, LossPct: 6, JitterMS: 4, Samples: 50}, PathStats{RTTMS: 12, LossPct: 0.2, JitterMS: 1, Samples: 50}, ptr(25.0))
	p.ServerLossPct = ptr(5.0)
	d := diagnose(Evidence{Link: cableLink(), Boost: p})
	wantVerdict(t, d, VerdictServer, ConfidenceHigh)
	if c := check(t, d, ruleISP); c.Status == CheckFound {
		t.Errorf("isp = %s %q", c.Status, c.Summary)
	}
	// The PC and the relay both lose pings to the server: no ping-limit
	// caveat needed.
	if f := strings.Join(d.Verdict.Facts, " "); strings.Contains(f, "ping limit") {
		t.Errorf("facts %q", f)
	}
}

// Only the relay's pings to the server are lost, and the leg is steady
// otherwise: servers often limit ping, so the verdict says it can't tell
// and is less sure, whether the PC's pings get answers or can't be sent.
// Jitter on the leg is not something a ping limit explains.
func TestVerdictServerLegLossMayBePingLimit(t *testing.T) {
	clean := PathStats{RTTMS: 12, LossPct: 0.2, JitterMS: 1, Samples: 50}
	for name, direct := range map[string]*PathStats{
		"direct clean":    {RTTMS: 30, LossPct: 0, JitterMS: 2, Samples: 50},
		"direct unknown":  nil,
		"direct too few":  {RTTMS: 30, LossPct: 10, JitterMS: 2, Samples: 5},
		"direct marginal": {RTTMS: 30, LossPct: 1.5, JitterMS: 2, Samples: 50},
	} {
		p := boostPath(PathStats{}, clean, ptr(25.0))
		p.Direct = direct
		p.ServerLossPct, p.ServerJitterMS = ptr(6.0), ptr(2.0)
		d := diagnose(Evidence{Link: cableLink(), Boost: p})
		wantVerdict(t, d, VerdictServer, ConfidenceMedium)
		if f := strings.Join(d.Verdict.Facts, " "); !strings.Contains(f, "limit ping") || !strings.Contains(f, "can't tell") {
			t.Errorf("%s: facts %q", name, f)
		}
		// From a route analysis: one step lower still.
		p.Source = PathAnalysis
		wantVerdict(t, diagnose(Evidence{Link: cableLink(), Analysis: p}), VerdictServer, ConfidenceLow)
	}
	// A jittery leg is the server's end at full confidence.
	p := boostPath(PathStats{RTTMS: 30, Samples: 50}, clean, ptr(25.0))
	p.ServerLossPct, p.ServerJitterMS = ptr(6.0), ptr(15.0)
	d := diagnose(Evidence{Link: cableLink(), Boost: p})
	wantVerdict(t, d, VerdictServer, ConfidenceHigh)
	if f := strings.Join(d.Verdict.Facts, " "); strings.Contains(f, "limit ping") {
		t.Errorf("jitter: facts %q", f)
	}
}

// The server check states the relay leg's loss when the relay reports it,
// and says so when it doesn't.
func TestServerCheckLegFact(t *testing.T) {
	relay := PathStats{RTTMS: 12, LossPct: 0.2, JitterMS: 1, Samples: 50}
	p := boostPath(PathStats{RTTMS: 30, Samples: 50}, relay, ptr(25.0))
	c := check(t, diagnose(Evidence{Link: cableLink(), Boost: p}), ruleServer)
	if f := strings.Join(c.Facts, " "); !strings.Contains(f, "25 ms (it doesn't report that leg's loss") {
		t.Errorf("unreported: %q", f)
	}
	p.ServerLossPct, p.ServerJitterMS = ptr(0.0), ptr(1.5)
	c = check(t, diagnose(Evidence{Link: cableLink(), Boost: p}), ruleServer)
	if f := strings.Join(c.Facts, " "); !strings.Contains(f, "25 ms, losing 0.0% of its pings with 1.5 ms jitter") {
		t.Errorf("reported: %q", f)
	}
	// The shared report carries them too, when reported.
	ev := Evidence{At: vNow, Link: cableLink(), Boost: p}
	txt := strings.Join(strings.Fields(DiagnosisReport{Diagnosis: diagnose(ev), Evidence: ev}.Text()), " ")
	if !strings.Contains(txt, "relay to server 25 ms, 0.0% loss, 1.5 ms jitter.") {
		t.Errorf("report: %s", txt)
	}
	p.ServerLossPct, p.ServerJitterMS = nil, nil
	txt = strings.Join(strings.Fields(DiagnosisReport{Diagnosis: diagnose(ev), Evidence: ev}.Text()), " ")
	if !strings.Contains(txt, "relay to server 25 ms.") {
		t.Errorf("report without leg loss: %s", txt)
	}
}

// The relay reporting no time to the server is all that is known: the
// hint says so, and doesn't claim that nobody can fix it.
func TestVerdictServerHintWording(t *testing.T) {
	p := boostPath(PathStats{RTTMS: 35, LossPct: 8, JitterMS: 6, Samples: 60}, PathStats{RTTMS: 10, LossPct: 0.2, JitterMS: 1, Samples: 60}, nil)
	d := diagnose(Evidence{Link: cableLink(), Boost: p})
	wantVerdict(t, d, VerdictServer, ConfidenceLow)
	all := d.Verdict.Title + " " + d.Verdict.Detail + " " + strings.Join(d.Verdict.Facts, " ")
	for _, bad := range []string{"no steady answer", "Neither you nor Lowpath"} {
		if strings.Contains(all, bad) {
			t.Errorf("hint claims %q: %s", bad, all)
		}
	}
	if !strings.Contains(all, "reports no time") || !strings.Contains(d.Verdict.Title, "may be") {
		t.Errorf("hint wording: %s", all)
	}
}

// The most one lost ping can read on the relay's leg is 1 of the relay's
// full 60-ping window, 1.7%: that leaves the verdict where it is with the
// leg unreported or clean. At 1 of 20 (5%) it used to turn the ISP's route
// into the game server's end at high confidence.
func TestVerdictOneLostLegPingDoesNotFlip(t *testing.T) {
	clean := PathStats{RTTMS: 12, LossPct: 0.2, JitterMS: 1, Samples: 50}
	oneLost := 100.0 / 60
	for _, leg := range []*float64{nil, ptr(0.0), ptr(oneLost)} {
		name := pctText(leg)
		// The direct route loses: the ISP's route, whatever the leg says.
		p := boostPath(PathStats{RTTMS: 30, LossPct: 6, JitterMS: 2, Samples: 50}, clean, ptr(25.0))
		p.ServerLossPct, p.ServerJitterMS = leg, ptr(1.0)
		wantVerdict(t, diagnose(Evidence{Link: cableLink(), Boost: p}), VerdictISP, ConfidenceMedium)
		// Every route is clean: nobody to blame.
		p = boostPath(PathStats{RTTMS: 30, LossPct: 0, JitterMS: 2, Samples: 50}, clean, ptr(25.0))
		p.ServerLossPct, p.ServerJitterMS = leg, ptr(1.0)
		d := diagnose(Evidence{Link: cableLink(), Boost: p})
		if d.Verdict.ID == VerdictServer {
			t.Errorf("leg %s%%: verdict %s (%s)", name, d.Verdict.ID, d.Verdict.Confidence)
		}
		if c := check(t, d, ruleServer); c.Status == CheckFound {
			t.Errorf("leg %s%%: server check %s %q", name, c.Status, c.Summary)
		}
	}
}

// The relay reports the leg's loss and jitter each on its own: loss waits
// for a full window and jitter for 20 replies in a row, so either can be
// known without the other. The text leaves out what isn't known rather
// than showing a dash for it.
func TestServerLegHalfKnownText(t *testing.T) {
	relay := PathStats{RTTMS: 12, LossPct: 0.2, JitterMS: 1, Samples: 50}
	for _, tc := range []struct {
		name         string
		loss, jitter *float64
		fact, report string
	}{
		{"loss only", ptr(1.0), nil, "25 ms, losing 1.0% of its pings.", "relay to server 25 ms, 1.0% loss."},
		{"jitter only", nil, ptr(1.5), "25 ms with 1.5 ms jitter (", "relay to server 25 ms, 1.5 ms jitter."},
	} {
		p := boostPath(PathStats{RTTMS: 30, Samples: 50}, relay, ptr(25.0))
		p.ServerLossPct, p.ServerJitterMS = tc.loss, tc.jitter
		ev := Evidence{At: vNow, Link: cableLink(), Boost: p}
		d := diagnose(ev)
		if f := strings.Join(check(t, d, ruleServer).Facts, " "); !strings.Contains(f, tc.fact) || strings.Contains(f, "—") {
			t.Errorf("%s: facts %q, want %q", tc.name, f, tc.fact)
		}
		txt := strings.Join(strings.Fields(DiagnosisReport{Diagnosis: d, Evidence: ev}.Text()), " ")
		if !strings.Contains(txt, tc.report) {
			t.Errorf("%s: report %s, want %q", tc.name, txt, tc.report)
		}
	}

	// The same when the leg is what the verdict blames.
	for _, tc := range []struct {
		name         string
		loss, jitter *float64
		want         string
	}{
		{"loss only", ptr(6.0), nil, "the relay's leg to the server loses 6.0%."},
		{"jitter only", nil, ptr(15.0), "the relay's leg to the server has 15 ms jitter."},
	} {
		p := boostPath(PathStats{RTTMS: 30, Samples: 50}, relay, ptr(25.0))
		p.ServerLossPct, p.ServerJitterMS = tc.loss, tc.jitter
		d := diagnose(Evidence{Link: cableLink(), Boost: p})
		if d.Verdict.ID != VerdictServer {
			t.Fatalf("%s: verdict %s", tc.name, d.Verdict.ID)
		}
		if f := strings.Join(d.Verdict.Facts, " "); !strings.Contains(f, tc.want) || strings.Contains(f, "—") {
			t.Errorf("%s: facts %q, want %q", tc.name, f, tc.want)
		}
	}
}

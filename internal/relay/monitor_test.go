package relay

import (
	"errors"
	"math"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lowpath/internal/proto"
)

var errNoReply = errors.New("no reply")

func observeRTT(m *monitor, a netip.Addr) (time.Duration, bool) {
	l := m.observe(a)
	return l.RTT, l.HasRTT
}

// The monitor reports the leg's loss and jitter from its latest pings, and
// only alongside a known RTT.
func TestMonitorReportsLossAndJitter(t *testing.T) {
	m := newMonitor(nil, time.Hour)
	a := netip.MustParseAddr("198.51.100.30")
	s := &server{lastUsed: time.Now()}
	m.servers[a] = s

	// Every fifth ping lost (20%), replies alternating 10 and 14 ms.
	replies := 0
	ping := func(i int) {
		t.Helper()
		var err error
		rtt := 10 * time.Millisecond
		if i%5 == 4 {
			err, rtt = errNoReply, 0
		} else {
			if replies%2 == 1 {
				rtt = 14 * time.Millisecond
			}
			replies++
		}
		if !m.record(a, s, rtt, err) {
			t.Fatal("server forgotten while in use")
		}
	}
	for i := range legJitterPairs {
		ping(i)
	}
	if l := m.observe(a); !l.HasRTT || l.HasLoss || l.HasJitter {
		t.Fatalf("after %d pings: %+v, want the RTT alone", legJitterPairs, l)
	}
	// 59 pings are 47 replies, enough for the jitter, but loss waits for a
	// full window.
	for i := legJitterPairs; i < legWindowSize-1; i++ {
		ping(i)
	}
	if l := m.observe(a); !l.HasRTT || l.HasLoss || !l.HasJitter {
		t.Fatalf("after %d pings: %+v, want the RTT and jitter, no loss yet", legWindowSize-1, l)
	}
	for i := legWindowSize - 1; i < 200; i++ {
		ping(i)
	}
	l := m.observe(a)
	if !l.HasLoss || l.LossPct != 20 {
		t.Errorf("loss %v/%v, want 20%%", l.LossPct, l.HasLoss)
	}
	if !l.HasJitter || l.Jitter < 3900*time.Microsecond || l.Jitter > 4*time.Millisecond {
		t.Errorf("jitter %v/%v, want close to the 4 ms steps", l.Jitter, l.HasJitter)
	}

	// Three misses in a row: the RTT is stale, and the misses aren't passed
	// on as a loss figure either.
	for range maxMisses {
		m.record(a, s, 0, errNoReply)
	}
	if l := m.observe(a); l != (proto.ServerLeg{}) {
		t.Fatalf("after %d misses in a row: %+v, want nothing known", maxMisses, l)
	}
}

func TestMonitorSmoothingAndMisses(t *testing.T) {
	m := newMonitor(nil, time.Hour) // record is driven by hand; no pinger runs
	a := netip.MustParseAddr("203.0.113.1")
	s := &server{lastUsed: time.Now()}
	m.servers[a] = s

	step := func(rtt time.Duration, err error, want time.Duration, known bool) {
		t.Helper()
		if !m.record(a, s, rtt, err) {
			t.Fatal("server forgotten while in use")
		}
		got, ok := observeRTT(m, a)
		if ok != known || (known && got != want) {
			t.Fatalf("after (%v, %v): got %v/%v, want %v/%v", rtt, err, got, ok, want, known)
		}
	}
	step(20*time.Millisecond, nil, 20*time.Millisecond, true) // first sample taken as is
	step(40*time.Millisecond, nil, 25*time.Millisecond, true) // EWMA: 20 + 0.25*(40-20)
	step(0, errNoReply, 25*time.Millisecond, true)            // one miss keeps the estimate
	step(0, errNoReply, 25*time.Millisecond, true)
	step(0, errNoReply, 0, false)                             // third miss in a row: unknown
	step(10*time.Millisecond, nil, 10*time.Millisecond, true) // restart from the fresh sample

	s.lastUsed = time.Now().Add(-serverIdle - time.Second)
	if m.record(a, s, time.Millisecond, nil) {
		t.Fatal("idle server kept")
	}
	if m.count() != 0 {
		t.Fatal("idle server still in the table")
	}
}

func TestMonitorPingsRightAwayThenPeriodically(t *testing.T) {
	var mu sync.Mutex
	calls := map[netip.Addr]int{}
	m := newMonitor(func(a netip.Addr, _ time.Duration) (time.Duration, error) {
		mu.Lock()
		calls[a]++
		mu.Unlock()
		return 5 * time.Millisecond, nil
	}, 10*time.Millisecond)
	defer m.stop()

	a := netip.MustParseAddr("198.51.100.1")
	m.touch(a)
	m.touch(a) // same server: still one pinger
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := calls[a]
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d pings in 2s at a 10ms interval", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d, ok := observeRTT(m, a); !ok || d != 5*time.Millisecond {
		t.Fatalf("observe = %v, %v", d, ok)
	}
	if m.count() != 1 {
		t.Fatalf("%d servers, want 1", m.count())
	}
}

func TestMonitorLimit(t *testing.T) {
	var running atomic.Int64
	m := newMonitor(func(netip.Addr, time.Duration) (time.Duration, error) {
		running.Add(1)
		return time.Millisecond, nil
	}, time.Hour)
	defer m.stop()

	base := netip.MustParseAddr("2001:db8::").As16()
	for i := 0; i < maxServers+10; i++ {
		b := base
		b[14], b[15] = byte(i>>8), byte(i)
		m.touch(netip.AddrFrom16(b))
	}
	if n := m.count(); n != maxServers {
		t.Fatalf("%d servers monitored, want the cap %d", n, maxServers)
	}
	if _, ok := observeRTT(m, netip.MustParseAddr("192.0.2.200")); ok {
		t.Fatal("server over the cap reported a RTT")
	}
	m.stop()
	if _, ok := observeRTT(m, netip.MustParseAddr("192.0.2.201")); ok || m.count() != maxServers {
		t.Fatal("stopped monitor accepted a new server")
	}
}

// Pings missed while the RTT is unknown are an outage, or a server that
// stopped answering ping; either way not a measured loss, so they don't
// stay in the window to be reported once replies come back.
func TestMonitorOutageMissesAreNotLoss(t *testing.T) {
	m := newMonitor(nil, time.Hour)
	a := netip.MustParseAddr("198.51.100.31")
	s := &server{lastUsed: time.Now()}
	m.servers[a] = s
	record := func(n int, err error) {
		t.Helper()
		for range n {
			if !m.record(a, s, 10*time.Millisecond, err) {
				t.Fatal("server forgotten while in use")
			}
		}
	}
	record(legWindowSize, nil)
	if l := m.observe(a); !l.HasLoss || l.LossPct != 0 {
		t.Fatalf("clean window: %+v", l)
	}
	// Ten misses in a row: the RTT goes unknown after maxMisses of them.
	record(10, errNoReply)
	if l := m.observe(a); l != (proto.ServerLeg{}) {
		t.Fatalf("during the outage: %+v, want nothing known", l)
	}
	// Replies again. The outage's misses would still be in a 60-ping window
	// here (10 of 60, 16.7%); none of them may be reported as loss.
	record(legWindowSize-10, nil)
	if l := m.observe(a); !l.HasRTT || (l.HasLoss && l.LossPct != 0) {
		t.Fatalf("%d replies after the outage: %+v, want the RTT and no loss", legWindowSize-10, l)
	}
	record(10, nil)
	if l := m.observe(a); !l.HasLoss || l.LossPct != 0 {
		t.Fatalf("a full window after the outage: %+v, want a known 0%% loss", l)
	}
	// A miss or two while the RTT stays known is loss, and is counted.
	record(1, errNoReply)
	if l := m.observe(a); !l.HasLoss || math.Abs(l.LossPct-100.0/legWindowSize) > 1e-9 {
		t.Fatalf("one miss in a full window: %+v, want 1 of %d", l, legWindowSize)
	}
}

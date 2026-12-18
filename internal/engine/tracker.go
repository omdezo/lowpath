package engine

import (
	"math"
	"sync"
	"time"
)

// Stats is what the UI shows for one path (or for the combined result).
//
// Up (the path answers) and the round trip are separate facts: a reply
// whose round trip spans a process stall proves the path works but says
// nothing about its latency, so it counts for Up and Loss and not for
// Samples. RTT, Server and Jitter are averages over Samples and mean nothing
// when Samples is 0, Up or not: consumers must show them as unknown then,
// never as 0 ms (RTTKnown).
type Stats struct {
	RTT     float64 `json:"rtt_ms"` // includes Server when the egress relay measured it
	Server  float64 `json:"server_ms"`
	Loss    float64 `json:"loss_pct"`
	Jitter  float64 `json:"jitter_ms"`
	Up      bool    `json:"up"`
	Samples int     `json:"samples"`
}

// RTTKnown reports whether RTT and Jitter rest on at least one measured
// round trip.
func (s Stats) RTTKnown() bool { return s.Samples > 0 }

// Score ranks paths: lower is better. Loss and jitter are weighted heavily
// because they are what players actually feel as lag spikes.
func (s Stats) Score() float64 {
	if !s.Up || !s.RTTKnown() {
		// Unknown is not fast: RTT 0 here was never measured.
		return math.Inf(1)
	}
	return s.RTT + 3*s.Jitter + 8*s.Loss
}

// measured reports whether s rests on at least one probe with an outcome: a
// reply, or none within probeTimeout. Probes still in flight count as
// neither, so until then Up is false without anything having been lost.
// Up counts too: a reply that spanned a stall is an outcome even though it
// is no sample, and a path in use that answered keeps its place.
func (s Stats) measured() bool { return s.Samples > 0 || s.Loss > 0 || s.Up }

const (
	ringSize     = 128
	statsWindow  = 50 // probes considered per live snapshot (~5 s at 10 Hz)
	probeTimeout = 1 * time.Second
)

type rec struct {
	seq   uint32
	sent  time.Time
	rtt   time.Duration // total, server leg included
	leg   time.Duration // relay->server part of rtt; -1 = not measured
	got   bool
	valid bool
}

// tracker records probe send/receive times and derives RTT, loss and jitter.
type tracker struct {
	mu   sync.Mutex
	ring [ringSize]rec
	next uint32
	// awake times probes out on the time the engine could read their
	// replies, not on wall time; nil: wall time. Set before the first probe.
	awake *awakeClock
}

func (t *tracker) send(now time.Time) uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next++
	t.ring[t.next%ringSize] = rec{seq: t.next, sent: now, leg: -1, valid: true}
	return t.next
}

// recv records a reply that arrived at now. It returns false for unknown or
// duplicate replies.
func (t *tracker) recv(seq uint32, now time.Time) bool { return t.recvLeg(seq, now, -1) }

// recvLeg is recv for a reply that also reports the egress relay's own round
// trip to the game server (leg >= 0); that leg is part of what the game feels,
// so it is added to the sample.
func (t *tracker) recvLeg(seq uint32, now time.Time, leg time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.pending(seq)
	if r == nil {
		return false
	}
	r.got = true
	r.rtt = now.Sub(r.sent)
	if leg >= 0 {
		r.rtt += leg
		r.leg = leg
	}
	return true
}

// recvRTT records a reply whose round trip was measured by someone else (the
// ICMP pinger times its own echo more precisely than our goroutine could).
func (t *tracker) recvRTT(seq uint32, rtt time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.pending(seq)
	if r == nil {
		return false
	}
	r.got = true
	r.rtt = rtt
	return true
}

func (t *tracker) pending(seq uint32) *rec {
	r := &t.ring[seq%ringSize]
	if !r.valid || r.seq != seq || r.got {
		return nil
	}
	return r
}

// reset forgets every sample (the measured target changed) but keeps the
// sequence counter, so late replies to old probes can't match new ones.
func (t *tracker) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ring = [ringSize]rec{}
}

func (t *tracker) stats(now time.Time) Stats { return t.statsN(now, statsWindow) }

func (t *tracker) statsN(now time.Time, window int) Stats {
	t.mu.Lock()
	defer t.mu.Unlock()
	var rtts []float64
	sent, lost := 0, 0
	var legSum float64
	legs := 0
	var lastGot time.Time
	for i := 0; i < ringSize && sent < window; i++ {
		r := t.ring[(t.next-uint32(i))%ringSize]
		if !r.valid || r.seq != t.next-uint32(i) {
			break
		}
		if !r.got && t.awake.age(r.sent, now) < probeTimeout {
			// Still in flight, or its reply may be among those queued while
			// the engine stalled: don't count it yet.
			continue
		}
		sent++
		if !r.got {
			lost++
			continue
		}
		if r.sent.After(lastGot) {
			lastGot = r.sent
		}
		if t.awake.stalled(r.sent, r.readAt()) >= stallMin {
			// Delivered, but its round trip spans a stall: it says how long
			// the engine stalled, not how slow the path is. (A reply sent
			// and read within a stall's settle time is a real sample.)
			continue
		}
		rtts = append(rtts, float64(r.rtt)/float64(time.Millisecond))
		if r.leg >= 0 {
			legSum += float64(r.leg) / float64(time.Millisecond)
			legs++
		}
	}
	s := Stats{Samples: len(rtts)}
	if sent > 0 {
		s.Loss = 100 * float64(lost) / float64(sent)
	}
	if legs > 0 {
		s.Server = legSum / float64(legs)
	}
	if len(rtts) > 0 {
		var sum float64
		for _, v := range rtts {
			sum += v
		}
		s.RTT = sum / float64(len(rtts))
		var sq float64
		for _, v := range rtts {
			sq += (v - s.RTT) * (v - s.RTT)
		}
		s.Jitter = math.Sqrt(sq / float64(len(rtts)))
	}
	s.Up = !lastGot.IsZero() && t.awake.age(lastGot, now) < probeTimeout+2*time.Second
	return s
}

// readAt is about when the reply was read: the round trip without the
// relay's leg to the server, which the relay measured on its own clock.
func (r rec) readAt() time.Time {
	at := r.sent.Add(r.rtt)
	if r.leg > 0 {
		at = at.Add(-r.leg)
	}
	return at
}

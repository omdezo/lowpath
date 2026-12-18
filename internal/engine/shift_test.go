package engine

import (
	"fmt"
	"math"
	"testing"
	"time"

	"lowpath/internal/netsim"
)

const ms = time.Millisecond

// modelOf is the burst model TStats would estimate for g (Gilbert's model:
// nothing lost in Good, everything in Bad), stepping every step.
func modelOf(g netsim.GilbertElliott, step time.Duration) BurstModel {
	return BurstModel{P01: g.P, P10: g.R, Step: step}
}

// wifi is roadmap L2's shared first hop: 3% loss in 8 ms bursts.
var wifi = netsim.GilbertTime(0.03, 8*ms, ms)

func TestChooseShift(t *testing.T) {
	// Anti-correlated loss (p + r > 1, λ < 0): the gain swings between odd
	// and even step counts, so the step decides.
	swing := BurstModel{P01: 0.23, P10: 0.97}  // πB 0.19, λ −0.2: 33x at odd steps, 4.5x at 2
	steady := BurstModel{P01: 0.33, P10: 0.97} // πB 0.25: only one step beats 5x
	at := func(m BurstModel, step time.Duration) BurstModel { m.Step = step; return m }
	for _, tc := range []struct {
		name   string
		m      BurstModel
		p      ShiftPolicy
		shift  time.Duration
		fit    ShiftFit
		needed time.Duration
	}{
		// #196: one mean burst (8 ms) gives under 3x; 13 ms is the shortest
		// shift that reaches 5x.
		{"3% in 8 ms bursts (L2)", modelOf(wifi, ms), DefaultShiftPolicy, 13 * ms, ShiftFits, 13 * ms},
		{"3% in 4 ms bursts", modelOf(netsim.GilbertTime(0.03, 4*ms, ms), ms), DefaultShiftPolicy, 6 * ms, ShiftFits, 6 * ms},
		{"short bursts stay at the floor", modelOf(netsim.GilbertTime(0.03, 2*ms, ms), ms), DefaultShiftPolicy, 4 * ms, ShiftFits, 4 * ms},
		{"one-step bursts stay at the floor", modelOf(netsim.GilbertTime(0.03, ms, ms), ms), DefaultShiftPolicy, 4 * ms, ShiftFits, 4 * ms},
		{"10x needs the whole budget", modelOf(wifi, ms), ShiftPolicy{Gain: 10, Min: 4 * ms, Max: 20 * ms}, 20 * ms, ShiftFits, 20 * ms},
		{"no gain asked for", modelOf(wifi, ms), ShiftPolicy{Gain: 1, Min: 4 * ms, Max: 20 * ms}, 4 * ms, ShiftFits, 4 * ms},
		{"no gain asked for, one-step bursts", modelOf(netsim.GilbertTime(0.03, ms, ms), ms), ShiftPolicy{Gain: 1, Min: 4 * ms, Max: 20 * ms}, 4 * ms, ShiftFits, 4 * ms},
		{"no floor", modelOf(wifi, ms), ShiftPolicy{Gain: 5, Max: 20 * ms}, 13 * ms, ShiftFits, 13 * ms},
		{"Min = Max", modelOf(wifi, ms), ShiftPolicy{Gain: 5, Min: 13 * ms, Max: 13 * ms}, 13 * ms, ShiftFits, 13 * ms},
		{"Min = Max, short of the target", modelOf(wifi, ms), ShiftPolicy{Gain: 5, Min: 12 * ms, Max: 12 * ms}, 12 * ms, ShiftClamped, 13 * ms},
		{"per-packet estimate at 16 ms spacing", modelOf(netsim.Gilbert(0.03, 2), 16*ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, 39 * ms},
		{"30 ms bursts hit the clamp", modelOf(netsim.GilbertTime(0.03, 30*ms, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, 50 * ms},
		{"endless bursts hit the clamp", modelOf(netsim.GilbertTime(0.03, 1e6*time.Hour, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, time.Hour},
		{"25% loss is out of reach", modelOf(netsim.GilbertTime(0.25, 8*ms, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftOutOfReach, 0},
		// The review of #246: 4 ms is two 2 ms steps, an even count, 4.5x.
		{"λ < 0, 2 ms steps: past the even step", at(swing, 2*ms), DefaultShiftPolicy, 5 * ms, ShiftFits, 5 * ms},
		{"λ < 0, 3 ms steps: past the even step", at(swing, 3*ms), DefaultShiftPolicy, 7 * ms, ShiftFits, 7 * ms},
		{"λ < 0, 30 ms steps: one step", at(swing, 30*ms), DefaultShiftPolicy, 4 * ms, ShiftFits, 4 * ms},
		{"λ < 0, 0.5 ms steps: settled", at(swing, 500*time.Microsecond), DefaultShiftPolicy, 4 * ms, ShiftFits, 4 * ms},
		{"λ < 0, 25% loss, 2 ms steps", at(steady, 2*ms), DefaultShiftPolicy, 20 * ms, ShiftOutOfReach, 0},
		{"λ < 0, 25% loss, 30 ms steps: one step beats 5x", at(steady, 30*ms), DefaultShiftPolicy, 4 * ms, ShiftFits, 4 * ms},
		{"p = r = 1 alternates", BurstModel{P01: 1, P10: 1, Step: 2 * ms}, DefaultShiftPolicy, 5 * ms, ShiftFits, 5 * ms},
		{"no loss", BurstModel{Step: ms}, DefaultShiftPolicy, 4 * ms, ShiftNoLoss, 0},
		{"no loss, one run at the start", BurstModel{P10: 1, Step: ms}, DefaultShiftPolicy, 4 * ms, ShiftNoLoss, 0},
		{"nothing measured", BurstModel{}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
		{"a loss run that never ended", BurstModel{P01: 0.01, Step: ms}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
		{"no step", BurstModel{P01: 0.01, P10: 0.1}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
		{"negative step", BurstModel{P01: 0.01, P10: 0.1, Step: -ms}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
		{"NaN", BurstModel{P01: math.NaN(), P10: 0.1, Step: ms}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
		{"above 1", BurstModel{P01: 0.01, P10: 1.5, Step: ms}, DefaultShiftPolicy, 4 * ms, ShiftUnknown, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := ChooseShift(tc.m, tc.p)
			t.Logf("shift %v (needed %v), %.2fx better than simultaneous copies", c.Shift, c.Needed, c.Gain)
			if c.Shift != tc.shift || c.Fit != tc.fit || c.Needed != tc.needed {
				t.Fatalf("got shift %v, fit %d, needed %v; want %v, %d, %v", c.Shift, c.Fit, c.Needed, tc.shift, tc.fit, tc.needed)
			}
			checkChoice(t, tc.m, tc.p, c)
		})
	}
}

// checkChoice checks c, ChooseShift's answer for m and p, against the
// model's gain at every whole millisecond within the policy's bounds: Fit
// agrees with Gain, Shift is the shortest that reaches the target, and
// none within the bounds does when it says none does.
func checkChoice(t *testing.T, m BurstModel, p ShiftPolicy, c ShiftChoice) {
	t.Helper()
	if !p.valid() {
		p = DefaultShiftPolicy
	}
	if c.Shift < p.Min || c.Shift > p.Max || c.Shift%ms != 0 {
		t.Errorf("shift %v outside %v..%v or not whole milliseconds", c.Shift, p.Min, p.Max)
	}
	if c.Fit == ShiftUnknown || c.Fit == ShiftNoLoss {
		if c.Shift != p.Min || c.Gain != 0 || c.Needed != 0 {
			t.Errorf("fit %d: shift %v, gain %.2f, needed %v; want Min %v, 0, 0", c.Fit, c.Shift, c.Gain, c.Needed, p.Min)
		}
		return
	}
	if g := m.gain(c.Shift); c.Gain != g {
		t.Errorf("gain %.4f, but the model gives %.4f at %v", c.Gain, g, c.Shift)
	}
	if reached := c.Gain >= p.Gain; reached != (c.Fit == ShiftFits) {
		t.Errorf("fit %d with gain %.3f against a target of %.1f", c.Fit, c.Gain, p.Gain)
	}
	end := p.Max // whole milliseconds that must all fall short of the target
	switch c.Fit {
	case ShiftFits:
		end = c.Shift - ms
		if c.Needed != c.Shift {
			t.Errorf("fits at %v, but needed %v", c.Shift, c.Needed)
		}
	case ShiftClamped:
		if c.Shift != p.Max || c.Needed <= p.Max {
			t.Errorf("clamped: shift %v, needed %v, Max %v", c.Shift, c.Needed, p.Max)
		}
		if g := m.gain(c.Needed); c.Needed < maxNeeded && g < p.Gain {
			t.Errorf("needed %v gives only %.3f", c.Needed, g)
		}
	case ShiftOutOfReach:
		if c.Shift != p.Max || c.Needed != 0 {
			t.Errorf("out of reach: shift %v, needed %v, Max %v", c.Shift, c.Needed, p.Max)
		}
	}
	for d := p.Min; d <= end; d += ms {
		if g := m.gain(d); g >= p.Gain {
			t.Errorf("fit %d at %v, but %v already gives %.3f", c.Fit, c.Shift, d, g)
			return
		}
	}
}

// Every model on a grid of loss, burst and step sizes, bursty and
// anti-correlated, gets an answer that agrees with its own gain.
func TestChooseShiftConsistent(t *testing.T) {
	steps := []time.Duration{300 * time.Microsecond, 500 * time.Microsecond, ms, 2 * ms, 3 * ms, 7 * ms, 16 * ms, 30 * ms}
	policies := []ShiftPolicy{DefaultShiftPolicy, {Gain: 2, Max: 50 * ms}, {Gain: 10, Min: 1 * ms, Max: 5 * ms}}
	for _, p01 := range []float64{0.001, 0.01, 0.1, 0.23, 0.33, 0.5, 0.9, 1} {
		for _, p10 := range []float64{0.01, 0.05, 0.3, 0.7, 0.97, 1} {
			for _, step := range steps {
				for _, p := range policies {
					m := BurstModel{P01: p01, P10: p10, Step: step}
					name := fmt.Sprintf("p01 %g, p10 %g, step %v, %gx in %v..%v", p01, p10, step, p.Gain, p.Min, p.Max)
					t.Run(name, func(t *testing.T) {
						c := ChooseShift(m, p)
						t.Logf("%+v", c)
						checkChoice(t, m, p, c)
					})
				}
			}
		}
	}
}

// A policy ChooseShift can't use is replaced by DefaultShiftPolicy.
func TestChooseShiftPolicyFallback(t *testing.T) {
	models := []BurstModel{modelOf(wifi, ms), {P01: 0.23, P10: 0.97, Step: 2 * ms}, {}}
	for _, tc := range []struct {
		name string
		p    ShiftPolicy
	}{
		{"zero", ShiftPolicy{}},
		{"gain NaN", ShiftPolicy{Gain: math.NaN(), Min: 4 * ms, Max: 20 * ms}},
		{"gain infinite", ShiftPolicy{Gain: math.Inf(1), Min: 4 * ms, Max: 20 * ms}},
		{"gain below 1", ShiftPolicy{Gain: 0.5, Min: 4 * ms, Max: 20 * ms}},
		{"Min above Max", ShiftPolicy{Gain: 5, Min: 20 * ms, Max: 4 * ms}},
		{"negative Min", ShiftPolicy{Gain: 5, Min: -ms, Max: 20 * ms}},
		{"Max above a second", ShiftPolicy{Gain: 5, Min: 4 * ms, Max: 2 * time.Second}},
		{"Min not whole milliseconds", ShiftPolicy{Gain: 5, Min: 4500 * time.Microsecond, Max: 20 * ms}},
		{"Max not whole milliseconds", ShiftPolicy{Gain: 5, Min: 4 * ms, Max: 20*ms + 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.p.valid() {
				t.Fatalf("%+v counts as valid", tc.p)
			}
			for _, m := range models {
				if got, want := ChooseShift(m, tc.p), ChooseShift(m, DefaultShiftPolicy); got != want {
					t.Errorf("model %+v: %+v, want the default policy's %+v", m, got, want)
				}
			}
		})
	}
	for _, p := range []ShiftPolicy{DefaultShiftPolicy, {Gain: 1}, {Gain: 5, Min: time.Second, Max: time.Second}} {
		if !p.valid() {
			t.Errorf("%+v counts as invalid", p)
		}
	}
}

// The closed form behind ChooseShift is netsim's JointLoss: for Gilbert
// models stepping every millisecond, the gain at n ms is JointLoss(0) /
// JointLoss(n). That includes #196's table (2.8x at 8 ms, 4.6x at 12 ms,
// 5.2x at 13 ms, 11x at 20 ms).
func TestShiftGainIsJointLoss(t *testing.T) {
	for _, g := range []netsim.GilbertElliott{
		wifi,
		netsim.GilbertTime(0.01, 25*ms, ms),
		netsim.GilbertTime(0.1, 3*ms, ms),
		netsim.GilbertTime(0.03, ms, ms),
	} {
		m := modelOf(g, ms)
		for n := range 60 {
			got, want := m.gain(time.Duration(n)*ms), g.JointLoss(0)/g.JointLoss(n)
			if g.JointLoss(n) < 1e-15 { // can't lose both: only rounding left
				if got < 1e9 {
					t.Errorf("%+v at %d ms: gain %.6f, want +Inf (JointLoss %g)", g, n, got, g.JointLoss(n))
				}
				continue
			}
			if math.Abs(got-want) > 1e-9*want {
				t.Errorf("%+v at %d ms: gain %.6f, JointLoss says %.6f", g, n, got, want)
			}
		}
	}
	m := modelOf(wifi, ms)
	for _, tc := range []struct {
		shift    time.Duration
		min, max float64
	}{{8 * ms, 2.8, 2.9}, {12 * ms, 4.6, 4.7}, {13 * ms, 5.2, 5.3}, {20 * ms, 10.9, 11}} {
		if g := m.gain(tc.shift); g < tc.min || g > tc.max {
			t.Errorf("%v: %.2fx, want %.1f to %.1f", tc.shift, g, tc.min, tc.max)
		}
	}
}

// TestChosenShiftOnSharedSegment is #196's acceptance: two lanes behind one
// netsim segment with fixed seeds, each packet's copies sent at the same
// instant and shifted by the chosen d. On 3% loss in 8 ms bursts the shift
// makes losing both copies at least 5x rarer; on 30 ms bursts the 20 ms
// clamp stops it short, ChooseShift says so, and its predicted gain is what
// the segment does.
func TestChosenShiftOnSharedSegment(t *testing.T) {
	const pairs = 1_000_000
	const gap = 100 * ms // between packets: 100 steps, nearly independent
	for _, tc := range []struct {
		name string
		g    netsim.GilbertElliott
		fit  ShiftFit
	}{
		{"3% in 8 ms bursts", wifi, ShiftFits},
		{"3% in 30 ms bursts", netsim.GilbertTime(0.03, 30*ms, ms), ShiftClamped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := ChooseShift(modelOf(tc.g, ms), DefaultShiftPolicy)
			if c.Fit != tc.fit {
				t.Fatalf("fit %d, want %d (shift %v, needed %v)", c.Fit, tc.fit, c.Shift, c.Needed)
			}
			seg := netsim.NewSampler(netsim.Profile{Burst: tc.g, Seed: 31})
			var together, shifted float64
			for i := range pairs {
				at := time.Duration(i) * gap
				a, _ := seg.Decide(at)
				b, _ := seg.Decide(at) // copy B at the same instant
				s, _ := seg.Decide(at + c.Shift)
				if a && b {
					together++
				}
				if a && s {
					shifted++
				}
			}
			want := tc.g.JointLoss(int(c.Shift / ms))
			tol := 5 * math.Sqrt(want/pairs)
			gain := together / math.Max(shifted, 1)
			t.Logf("shift %v: both lost %.5f at once, %.5f shifted (want %.5f ± %.5f): %.2fx, predicted %.2fx",
				c.Shift, together/pairs, shifted/pairs, want, tol, gain, c.Gain)
			if math.Abs(shifted/pairs-want) > tol {
				t.Errorf("shifted copies both lost %.5f, want %.5f ± %.5f", shifted/pairs, want, tol)
			}
			if reached := gain >= DefaultShiftPolicy.Gain; reached != (c.Fit == ShiftFits) {
				t.Errorf("measured %.2fx with fit %d", gain, c.Fit)
			}
		})
	}
}

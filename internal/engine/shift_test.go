package engine

import (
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
		{"short bursts stay at the floor", modelOf(netsim.GilbertTime(0.03, 2*ms, ms), ms), DefaultShiftPolicy, 4 * ms, ShiftFits, 3 * ms},
		{"one-step bursts: the next step is enough", modelOf(netsim.GilbertTime(0.03, ms, ms), ms), DefaultShiftPolicy, 4 * ms, ShiftFits, ms},
		{"10x needs the whole budget", modelOf(wifi, ms), ShiftPolicy{Gain: 10, Min: 4 * ms, Max: 20 * ms}, 20 * ms, ShiftFits, 20 * ms},
		{"no gain asked for", modelOf(wifi, ms), ShiftPolicy{Gain: 1, Min: 4 * ms, Max: 20 * ms}, 4 * ms, ShiftFits, 0},
		{"no gain asked for, one-step bursts", modelOf(netsim.GilbertTime(0.03, ms, ms), ms), ShiftPolicy{Gain: 1, Min: 4 * ms, Max: 20 * ms}, 4 * ms, ShiftFits, 0},
		{"per-packet estimate at 16 ms spacing", modelOf(netsim.Gilbert(0.03, 2), 16*ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, 39 * ms},
		{"30 ms bursts hit the clamp", modelOf(netsim.GilbertTime(0.03, 30*ms, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, 50 * ms},
		{"endless bursts hit the clamp", modelOf(netsim.GilbertTime(0.03, 1e6*time.Hour, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftClamped, time.Hour},
		{"25% loss is out of reach", modelOf(netsim.GilbertTime(0.25, 8*ms, ms), ms), DefaultShiftPolicy, 20 * ms, ShiftOutOfReach, 0},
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
			switch c.Fit {
			case ShiftUnknown, ShiftNoLoss:
				if c.Gain != 0 {
					t.Errorf("gain %.2f with nothing to predict from", c.Gain)
				}
				return
			case ShiftFits:
				if c.Gain < tc.p.Gain {
					t.Errorf("fits, but the gain is %.2f, below %.1f", c.Gain, tc.p.Gain)
				}
			default:
				if c.Gain >= tc.p.Gain {
					t.Errorf("fit %d, but the gain is %.2f, at least %.1f", c.Fit, c.Gain, tc.p.Gain)
				}
			}
			// Needed is the shortest whole-millisecond shift that gets there.
			if c.Needed > 0 && c.Needed < time.Hour {
				if g := tc.m.gain(c.Needed); g < tc.p.Gain {
					t.Errorf("at the needed %v the gain is %.3f, below %.1f", c.Needed, g, tc.p.Gain)
				}
				if g := tc.m.gain(c.Needed - ms); g >= tc.p.Gain {
					t.Errorf("%v already gives %.3f, so %v isn't the shortest", c.Needed-ms, g, c.Needed)
				}
			}
		})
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

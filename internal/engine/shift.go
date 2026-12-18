package engine

import (
	"math"
	"time"
)

// Time-shifted duplicates (roadmap L2): when the lanes share a bursty hop
// such as the player's Wi-Fi, copies sent at the same instant die in the
// same fade, and only a copy sent later gets through. How much later
// follows from the measured burst model, not the mean burst alone: with
// Gilbert-Elliott bursts (geometric lengths) a shift of one mean burst
// makes losing both copies only about 3x rarer than sending them at once,
// and 5x takes about 1.6 mean bursts (13 ms for 3% loss in 8 ms bursts;
// see netsim.GilbertElliott.JointLoss and #196).

// BurstModel is a lane's measured Gilbert loss model, as TStats reports it
// (tstats.Lane.P01 and P10): a chain between Good, where nothing is lost,
// and Bad, where everything is, that steps once per Step.
type BurstModel struct {
	P01 float64 // Good -> Bad per step (Gilbert's p)
	P10 float64 // Bad -> Good per step (r); the mean burst is Step/P10
	// Step is the time between the samples the estimate came from: the
	// lane's packet interval for TStats' per-number counts.
	Step time.Duration
}

// ShiftPolicy is what the time shift aims for and the bounds it stays in.
type ShiftPolicy struct {
	// Gain is the target: losing both copies at least this many times less
	// often than copies sent at the same instant (roadmap L2: 5).
	Gain float64
	// Min and Max bound the shift. Max is the latency budget: the second
	// copy is late by the shift whenever the first one is lost.
	Min, Max time.Duration
}

// DefaultShiftPolicy is roadmap L2's: 5x fewer joint losses than
// simultaneous copies, within 4 to 20 ms.
var DefaultShiftPolicy = ShiftPolicy{Gain: 5, Min: 4 * time.Millisecond, Max: 20 * time.Millisecond}

// ShiftFit says how a chosen shift relates to the policy's target, so the
// UI can say why a shift is what it is.
type ShiftFit uint8

const (
	// ShiftUnknown: no usable burst model (nothing measured yet, a loss run
	// that never ended, values out of range). The shift is the policy's Min.
	ShiftUnknown ShiftFit = iota
	// ShiftNoLoss: the lane lost nothing, so there is nothing to shift
	// past. The shift is the policy's Min.
	ShiftNoLoss
	// ShiftFits: the shift reaches the target within the bounds.
	ShiftFits
	// ShiftClamped: reaching the target needs more than the policy's Max,
	// so the shift stops at Max and falls short of the target. The UI says
	// so.
	ShiftClamped
	// ShiftOutOfReach: no shift reaches the target, because even copies
	// far apart lose together too often: with loss l, independent copies
	// are only 1/l times better than simultaneous ones, so above 20% loss
	// 5x is out of reach. The shift is the policy's Max; the UI says so.
	ShiftOutOfReach
)

// ShiftChoice is the shift for a burst model and what it is expected to do.
type ShiftChoice struct {
	Shift time.Duration // how long after the first copy to send the second
	Fit   ShiftFit
	// Gain is the model's prediction at Shift: how many times less often
	// both copies are lost than when sent at the same instant. 0 when Fit
	// is ShiftUnknown or ShiftNoLoss (nothing to predict from).
	Gain float64
	// Needed is the shortest shift that reaches the target, before the
	// bounds (at most an hour); 0 when Fit is ShiftUnknown, ShiftNoLoss or ShiftOutOfReach.
	Needed time.Duration
}

// ChooseShift picks the time shift for the second copy: the shortest one
// at which the model loses both copies at most 1/p.Gain as often as copies
// sent at once, rounded up to a whole millisecond and kept within p.Min
// and p.Max.
//
// For Gilbert's model with stationary Bad share πB = p/(p+r) and
// λ = 1 − p − r, two packets n steps apart are both lost with probability
// πB·(πB + (1−πB)·λⁿ), and πB for n = 0, so the gain is
// 1/(πB + (1−πB)·λⁿ). It reaches G once λⁿ ≤ (1/G − πB)/(1−πB), which
// needs πB < 1/G. A shift that isn't a whole number of steps uses λ to a
// fractional power, as the continuous-time process the chain samples.
func ChooseShift(m BurstModel, p ShiftPolicy) ShiftChoice {
	if !m.valid() {
		return ShiftChoice{Shift: p.Min, Fit: ShiftUnknown}
	}
	if m.P01 == 0 {
		return ShiftChoice{Shift: p.Min, Fit: ShiftNoLoss}
	}
	bad := m.P01 / (m.P01 + m.P10)
	clamp := func(d time.Duration) time.Duration { return min(max(d, p.Min), p.Max) }

	x := (1/p.Gain - bad) / (1 - bad)
	if x <= 0 {
		return ShiftChoice{Shift: p.Max, Fit: ShiftOutOfReach, Gain: m.gain(p.Max)}
	}
	var needed time.Duration // x ≥ 1: the target is no gain, any shift does
	if lnLambda, ok := m.lnLambda(); x < 1 && !ok {
		// λ ≤ 0: Bad is followed by Bad at most as often as on average, so
		// one step is enough (the chain's λⁿ is then ≤ 0 < x).
		needed = ceilMS(m.Step)
	} else if x < 1 {
		steps := math.Log(x) / lnLambda
		// Bursts of hours would overflow a Duration; past the bounds the
		// exact value doesn't matter.
		needed = ceilMS(time.Duration(math.Ceil(min(steps*float64(m.Step), float64(time.Hour)))))
	}
	d := clamp(needed)
	fit := ShiftFits
	if needed > d {
		fit = ShiftClamped
	}
	return ShiftChoice{Shift: d, Fit: fit, Gain: m.gain(d), Needed: needed}
}

// valid reports whether m is a model ChooseShift can work with: a positive
// step and probabilities in 0..1, with bursts that end (P10 > 0) once
// anything was lost.
func (m BurstModel) valid() bool {
	in01 := func(v float64) bool { return v >= 0 && v <= 1 } // false for NaN
	return m.Step > 0 && in01(m.P01) && in01(m.P10) && (m.P01 == 0 || m.P10 > 0)
}

// gain is how many times less often copies d apart are both lost than
// copies sent at once (see ChooseShift): 1 over the chance of being in Bad
// d after being in Bad. +Inf when the model can't lose both (P10 = 1, one
// step apart).
func (m BurstModel) gain(d time.Duration) float64 {
	bad := m.P01 / (m.P01 + m.P10)
	steps := float64(max(d, 0)) / float64(m.Step)
	var corr float64
	if lnLambda, ok := m.lnLambda(); ok {
		corr = math.Exp(lnLambda * steps)
	} else {
		// λ < 0 has no fractional power: a shift into the next step
		// counts as a whole step.
		corr = math.Pow(1-m.P01-m.P10, math.Ceil(steps))
	}
	return 1 / max(bad+(1-bad)*corr, 0)
}

// lnLambda is ln(1 − p − r), the rate at which the chain forgets its state
// per step, computed so that very long bursts (p + r near 0) don't round λ
// to 1. ok is false when λ ≤ 0.
func (m BurstModel) lnLambda() (float64, bool) {
	if m.P01+m.P10 >= 1 {
		return 0, false
	}
	return math.Log1p(-(m.P01 + m.P10)), true
}

// ceilMS rounds d up to a whole millisecond, the shift timer's resolution.
func ceilMS(d time.Duration) time.Duration {
	return (d + time.Millisecond - 1) / time.Millisecond * time.Millisecond
}

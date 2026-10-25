package field

import (
	"math"
	"math/rand"

	"traffic-studio/internal/model"
)

// Fault kinds (FLT-01..03).
const (
	FaultStuckOn      = "stuck_on"     // detector reports permanent presence
	FaultStuckOff     = "stuck_off"    // detector reports nothing
	FaultIntermittent = "intermittent" // readings drop out at random
	FaultNoisy        = "noisy"        // counts gain random errors
	FaultBias         = "bias"         // counts scaled by Value
	FaultCommsLoss    = "comms_loss"   // site unreachable: stale state, commands fail
	FaultSignalsOff   = "signals_off"  // signals dark (handled by the session)
)

// Fault applies to one detector or site; times are simulation seconds.
type Fault = model.Fault

func active(f Fault, t float64) bool { return t >= f.FromS && (f.ToS == 0 || t < f.ToS) }

// Faulty wraps an adapter and corrupts what it reports, so strategies and
// the supervisor can be tested against bad field data. It is deterministic
// for a given seed.
type Faulty struct {
	Inner  Adapter
	Faults []Fault

	rng      *rand.Rand
	frozen   map[string]SignalState // site state at comms loss
	lastTrue map[string]int         // true cumulative count at the previous snapshot
	reported map[string]float64     // reported cumulative count (fractional for bias)
	lastTime float64
}

func NewFaulty(inner Adapter, faults []Fault, seed int64) *Faulty {
	return &Faulty{Inner: inner, Faults: faults, rng: rand.New(rand.NewSource(seed)),
		frozen: map[string]SignalState{}, lastTrue: map[string]int{}, reported: map[string]float64{}}
}

func (f *Faulty) Sites() []Site { return f.Inner.Sites() }

func (f *Faulty) fault(kind, target string, t float64) (Fault, bool) {
	for _, x := range f.Faults {
		if x.Kind == kind && x.Target == target && active(x, t) {
			return x, true
		}
	}
	return Fault{}, false
}

func (f *Faulty) Snapshot() Snapshot {
	snap := f.Inner.Snapshot()
	t := snap.Time
	f.lastTime = t
	for i, s := range snap.Signals {
		if _, lost := f.fault(FaultCommsLoss, s.Site, t); lost {
			old, ok := f.frozen[s.Site]
			if !ok {
				old = s
				f.frozen[s.Site] = old
			}
			old.Comms = false
			snap.Signals[i] = old
			continue
		}
		delete(f.frozen, s.Site)
	}
	out := snap.Detectors[:0]
	for _, d := range snap.Detectors {
		if _, lost := f.fault(FaultCommsLoss, d.Site, t); lost {
			continue
		}
		if d, ok := f.corrupt(d, t); ok {
			out = append(out, d)
		}
	}
	snap.Detectors = out
	return snap
}

// corrupt applies detector faults to the counts since the previous
// snapshot, so cumulative counts stay continuous and never fall. It returns
// false to drop the reading.
func (f *Faulty) corrupt(d DetectorReading, t float64) (DetectorReading, bool) {
	last, seen := f.lastTrue[d.ID]
	if !seen {
		last = d.Count
		f.reported[d.ID] = float64(d.Count)
	}
	delta := float64(d.Count - last)
	f.lastTrue[d.ID] = d.Count
	var active *Fault
	for _, k := range []string{FaultStuckOn, FaultStuckOff, FaultIntermittent, FaultNoisy, FaultBias} {
		if x, ok := f.fault(k, d.ID, t); ok {
			active = &x
			break
		}
	}
	drop := false
	if active != nil {
		switch active.Kind {
		case FaultStuckOn:
			d.Present, d.Occupancy, d.SpeedMS = true, 100, 0
			delta = 0
		case FaultStuckOff:
			d.Present, d.Occupancy, d.SpeedMS = false, 0, -1
			delta = 0
		case FaultIntermittent:
			p := active.Value
			if p <= 0 {
				p = 0.5
			}
			if f.rng.Float64() < p {
				drop, delta = true, 0 // pulses during the drop-out are lost
			}
		case FaultNoisy:
			sd := active.Value
			if sd <= 0 {
				sd = 1
			}
			delta = math.Max(0, delta+f.rng.NormFloat64()*sd)
			d.Occupancy = math.Max(0, math.Min(100, d.Occupancy+f.rng.NormFloat64()*sd*5))
		case FaultBias:
			delta *= active.Value
			d.Occupancy = math.Min(100, d.Occupancy*active.Value)
		}
	}
	f.reported[d.ID] += delta
	d.Count = int(f.reported[d.ID])
	return d, !drop
}

func (f *Faulty) Command(cmd Command) Result {
	if _, lost := f.fault(FaultCommsLoss, cmd.Site, f.lastTime); lost {
		return rejected("comms_loss")
	}
	return f.Inner.Command(cmd)
}

// Package control hosts control strategies (spec §5.9). A strategy decides
// stages for the intersections assigned to it; the host builds its inputs
// from the field interface every control interval and applies its commands
// through the safety supervisor. Strategies are built in (registered here)
// or external, speaking the Control Adapter Protocol over NATS.
package control

import (
	"context"
	"errors"

	"traffic-studio/sdk/go/cap"
)

// FixedTime is the built-in default: intersections run their timing plans
// and schedules in the virtual controller, so the host sends it nothing.
const FixedTime = "fixed_time"

// Strategy is a control algorithm for a set of intersections in one run.
type Strategy interface {
	// Start receives the static description; an error leaves the
	// intersections on their fallback plans.
	Start(ctx context.Context, d *cap.Describe) error
	// Tick returns the commands for one control interval. ctx carries the
	// lockstep deadline.
	Tick(ctx context.Context, t *cap.Tick) ([]cap.Command, error)
	End(ctx context.Context, e *cap.End)
}

// Builtin creates a built-in strategy by name.
type Builtin func() Strategy

// Builtins are the registered built-in strategies besides fixed_time.
// Adding one needs only a file in this package that registers it.
var Builtins = map[string]Builtin{}

// ErrDeadline reports a strategy that did not answer in time.
var ErrDeadline = errors.New("deadline missed")

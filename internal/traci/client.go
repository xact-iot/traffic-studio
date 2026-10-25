// Package traci is a native Go client for SUMO's TraCI protocol (FLD-06).
// It implements the subset the service needs: version negotiation,
// simulation steps, variable and context subscriptions, get and set
// commands, state save and load, and clean close. Commands can be batched
// into one message to reduce round trips.
package traci

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Error is a TraCI error status returned by SUMO for a command.
type Error struct {
	Command byte
	Code    byte
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("traci command 0x%02x failed: %s", e.Command, e.Message)
}

// ErrClosed is returned after the connection has been closed or lost.
var ErrClosed = errors.New("traci: connection closed")

// Conn is a TraCI connection. It is safe for use by one goroutine at a time;
// a mutex serialises callers.
type Conn struct {
	mu      sync.Mutex
	c       net.Conn
	timeout time.Duration
	buf     []byte
	closed  bool
}

// Dial connects to SUMO, retrying until ctx expires (SUMO opens its port a
// moment after the process starts).
func Dial(ctx context.Context, addr string) (*Conn, error) {
	var d net.Dialer
	var lastErr error
	for {
		c, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			if tc, ok := c.(*net.TCPConn); ok {
				tc.SetNoDelay(true)
			}
			return &Conn{c: c, timeout: 120 * time.Second}, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connect to SUMO at %s: %w", addr, lastErr)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// SetTimeout sets the per-exchange read/write deadline.
func (c *Conn) SetTimeout(d time.Duration) { c.mu.Lock(); c.timeout = d; c.mu.Unlock() }

// exchange sends commands in one message and returns a reader positioned
// after all status responses. Each command's status is checked in order.
func (c *Conn) exchange(cmds ...[]byte) (*reader, error) {
	if c.closed {
		return nil, ErrClosed
	}
	total := 4
	for _, cmd := range cmds {
		total += len(cmd)
	}
	msg := make([]byte, 0, total)
	msg = binary.BigEndian.AppendUint32(msg, uint32(total))
	for _, cmd := range cmds {
		msg = append(msg, cmd...)
	}
	c.c.SetDeadline(time.Now().Add(c.timeout))
	if _, err := c.c.Write(msg); err != nil {
		c.fail()
		return nil, fmt.Errorf("traci write: %w", err)
	}
	var hdr [4]byte
	if _, err := io.ReadFull(c.c, hdr[:]); err != nil {
		c.fail()
		return nil, fmt.Errorf("traci read (SUMO may have exited): %w", err)
	}
	n := int(binary.BigEndian.Uint32(hdr[:])) - 4
	if n < 0 || n > 1<<30 {
		c.fail()
		return nil, errors.New("traci: invalid message length")
	}
	if cap(c.buf) < n {
		c.buf = make([]byte, n)
	}
	c.buf = c.buf[:n]
	if _, err := io.ReadFull(c.c, c.buf); err != nil {
		c.fail()
		return nil, fmt.Errorf("traci read: %w", err)
	}
	r := &reader{b: c.buf}
	var firstErr error
	for _, cmd := range cmds {
		id := cmd[1]
		if cmd[0] == 0 {
			id = cmd[5]
		}
		start := r.pos
		length := r.length()
		got := r.u8()
		code := r.u8()
		desc := r.str()
		if r.err != nil {
			c.fail()
			return nil, r.err
		}
		// Skip any padding inside the status block.
		if end := start + length; end > r.pos && end <= len(r.b) {
			r.pos = end
		}
		if got != id {
			c.fail()
			return nil, fmt.Errorf("traci: answer for 0x%02x received for command 0x%02x", got, id)
		}
		if code != RTypeOK && firstErr == nil {
			firstErr = &Error{Command: id, Code: code, Message: desc}
		}
	}
	if firstErr != nil {
		// On an error SUMO sends no further response content.
		return nil, firstErr
	}
	return r, nil
}

func (c *Conn) fail() {
	c.closed = true
	c.c.Close()
}

// Version returns SUMO's TraCI API version and version string.
func (c *Conn) Version() (int, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, err := c.exchange(command(CmdGetVersion, nil))
	if err != nil {
		return 0, "", err
	}
	r.length()
	if id := r.u8(); id != CmdGetVersion {
		return 0, "", fmt.Errorf("traci: unexpected version response 0x%02x", id)
	}
	api := int(r.i32())
	s := r.str()
	return api, s, r.err
}

// SubscriptionResult is one subscription's values after a step.
type SubscriptionResult struct {
	Response byte
	ObjectID string
	Context  bool
	Domain   byte
	Vars     []VarValue      // variable subscriptions
	Objects  []ContextObject // context subscriptions
}

type VarValue struct {
	ID    byte
	OK    bool
	Value Value
}

type ContextObject struct {
	ID   string
	Vars []VarValue
}

func (r *reader) subscription() SubscriptionResult {
	r.length()
	res := SubscriptionResult{Response: r.u8()}
	res.ObjectID = r.str()
	// Variable responses are 0xe0..0xef (and higher domain ranges); context
	// responses are 0x90..0x9f.
	res.Context = res.Response >= 0x90 && res.Response <= 0x9f
	if res.Context {
		res.Domain = r.u8()
	}
	nVars := int(r.u8())
	if !res.Context {
		res.Vars = make([]VarValue, nVars)
		for i := range res.Vars {
			res.Vars[i] = r.varValue()
		}
		return res
	}
	nObj := int(r.i32())
	if nObj < 0 || nObj > len(r.b) {
		r.err = errors.New("traci: invalid context object count")
		return res
	}
	res.Objects = make([]ContextObject, nObj)
	for i := range res.Objects {
		res.Objects[i].ID = r.str()
		res.Objects[i].Vars = make([]VarValue, nVars)
		for j := range res.Objects[i].Vars {
			res.Objects[i].Vars[j] = r.varValue()
		}
	}
	return res
}

func (r *reader) varValue() VarValue {
	v := VarValue{ID: r.u8()}
	status := r.u8()
	if status != RTypeOK {
		// Error values are sent as a typed string.
		r.value()
		return v
	}
	v.OK = true
	v.Value = r.value()
	return v
}

// Step advances the simulation to targetTime (0 = one step) and returns the
// subscription results.
func (c *Conn) Step(targetTime float64) ([]SubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w writer
	w.f64(targetTime)
	r, err := c.exchange(command(CmdSimStep, w.b))
	if err != nil {
		return nil, err
	}
	n := int(r.i32())
	if n < 0 || n > len(r.b) {
		return nil, errors.New("traci: invalid subscription count")
	}
	out := make([]SubscriptionResult, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, r.subscription())
		if r.err != nil {
			return nil, r.err
		}
	}
	return out, nil
}

// Subscribe subscribes to variables of an object in a domain.
func (c *Conn) Subscribe(domain byte, objectID string, vars []byte) (SubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w writer
	w.f64(InvalidDouble) // begin and end: always (as SUMO's own client)
	w.f64(InvalidDouble)
	w.str(objectID)
	w.u8(byte(len(vars)))
	for _, v := range vars {
		w.u8(v)
	}
	r, err := c.exchange(command(CmdSubscribe(domain), w.b))
	if err != nil {
		return SubscriptionResult{}, err
	}
	res := r.subscription()
	return res, r.err
}

// SubscribeContext subscribes to variables of all objects of contextDomain
// within dist metres of objectID (an object of domain).
func (c *Conn) SubscribeContext(domain byte, objectID string, contextDomain byte, dist float64, vars []byte) (SubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w writer
	w.f64(InvalidDouble)
	w.f64(InvalidDouble)
	w.str(objectID)
	w.u8(CmdGet(contextDomain)) // the protocol identifies the context domain by its get command
	w.f64(dist)
	w.u8(byte(len(vars)))
	for _, v := range vars {
		w.u8(v)
	}
	r, err := c.exchange(command(CmdSubscribeContext(domain), w.b))
	if err != nil {
		return SubscriptionResult{}, err
	}
	res := r.subscription()
	return res, r.err
}

// Get reads one variable of an object. params are optional typed parameters.
func (c *Conn) Get(domain, variable byte, objectID string, params ...func(*writer)) (Value, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w writer
	w.u8(variable)
	w.str(objectID)
	for _, p := range params {
		p(&w)
	}
	r, err := c.exchange(command(CmdGet(domain), w.b))
	if err != nil {
		return Value{}, err
	}
	r.length()
	if resp := r.u8(); resp != CmdGet(domain)+0x10 {
		return Value{}, fmt.Errorf("traci: unexpected get response 0x%02x", resp)
	}
	r.u8()  // variable
	r.str() // object
	v := r.value()
	return v, r.err
}

// SetCommand is one queued set-variable command for Batch.
type SetCommand struct {
	Domain   byte
	Variable byte
	ObjectID string
	value    func(*writer)
}

// SetString builds a set command with a string value.
func SetString(domain, variable byte, objectID, value string) SetCommand {
	return SetCommand{domain, variable, objectID, func(w *writer) { w.typedString(value) }}
}

// SetDouble builds a set command with a double value.
func SetDouble(domain, variable byte, objectID string, value float64) SetCommand {
	return SetCommand{domain, variable, objectID, func(w *writer) { w.typedDouble(value) }}
}

// SetStringList builds a set command with a string list value.
func SetStringList(domain, variable byte, objectID string, value []string) SetCommand {
	return SetCommand{domain, variable, objectID, func(w *writer) { w.typedStringList(value) }}
}

// AddRoute defines a route from a list of edges.
func AddRoute(id string, edges []string) SetCommand {
	return SetStringList(DomRoute, VarAdd, id, edges)
}

// AddVehicle inserts a vehicle on a route ("now" departs at once).
func AddVehicle(id, route, vtype, depart, departLane, departPos, departSpeed string) SetCommand {
	return SetCommand{DomVehicle, VarAddFull, id, func(w *writer) {
		w.u8(TypeCompound)
		w.i32(14)
		for _, v := range []string{route, vtype, depart, departLane, departPos, departSpeed, "current", "max", "current", "", "", ""} {
			w.typedString(v)
		}
		w.typedInt(0)
		w.typedInt(0)
	}}
}

// SetStop makes a vehicle stop on a lane (index) at pos for duration
// seconds.
func SetStop(vehicle, edge string, pos float64, lane byte, duration float64) SetCommand {
	return SetCommand{DomVehicle, VarStop, vehicle, func(w *writer) {
		w.u8(TypeCompound)
		w.i32(7)
		w.typedString(edge)
		w.typedDouble(pos)
		w.u8(TypeByte)
		w.u8(lane)
		w.typedDouble(duration)
		w.u8(TypeByte)
		w.u8(0)
		w.typedDouble(InvalidDouble)
		w.typedDouble(InvalidDouble)
	}}
}

// CopyType creates vehicle type newID as a copy of id.
func CopyType(id, newID string) SetCommand {
	return SetString(DomVehicleType, VarCopy, id, newID)
}

// Reroute recomputes a vehicle's route by current travel times.
func Reroute(vehicle string) SetCommand {
	return SetCommand{DomVehicle, VarReroute, vehicle, func(w *writer) {
		w.u8(TypeCompound)
		w.i32(0)
	}}
}

// RemoveVehicle removes a vehicle (reason 2 = vaporized).
func RemoveVehicle(vehicle string) SetCommand {
	return SetCommand{DomVehicle, VarRemove, vehicle, func(w *writer) {
		w.u8(TypeByte)
		w.u8(2)
	}}
}

// Batch sends several set commands in one message.
func (c *Conn) Batch(cmds []SetCommand) error {
	if len(cmds) == 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	frames := make([][]byte, len(cmds))
	for i, s := range cmds {
		var w writer
		w.u8(s.Variable)
		w.str(s.ObjectID)
		s.value(&w)
		frames[i] = command(CmdSet(s.Domain), w.b)
	}
	_, err := c.exchange(frames...)
	return err
}

// ConvertToGeo converts a network position to lon/lat using SUMO's own
// projection; used to verify the service's converter.
func (c *Conn) ConvertToGeo(x, y float64) (lon, lat float64, err error) {
	v, err := c.Get(DomSim, VarPositionConversion, "", func(w *writer) {
		w.u8(TypeCompound)
		w.i32(2)
		w.u8(Position2D)
		w.f64(x)
		w.f64(y)
		w.u8(TypeUByte)
		w.u8(PositionLonLat)
	})
	if err != nil {
		return 0, 0, err
	}
	return v.X, v.Y, nil
}

// SaveState writes SUMO's state to path.
func (c *Conn) SaveState(path string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w writer
	w.u8(CmdSaveState)
	w.str("")
	w.typedString(path)
	_, err := c.exchange(command(CmdSet(DomSim), w.b))
	return err
}

// Close ends the simulation; SUMO then writes its outputs and exits.
func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	_, err := c.exchange(command(CmdClose, nil))
	c.closed = true
	c.c.Close()
	return err
}

// Abort drops the connection without the close handshake.
func (c *Conn) Abort() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.fail()
	}
}

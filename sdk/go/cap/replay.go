package cap

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
)

// Record is one line of a recorded CAP exchange: a message from the service
// and the adapter's reply. The service writes these for runs with external
// adapters (cap-<adapter>.jsonl.gz in the run's outputs).
type Record struct {
	Msg   json.RawMessage `json:"msg"`
	Reply json.RawMessage `json:"reply,omitempty"`
}

// ReplayResult summarises a replay.
type ReplayResult struct {
	Ticks     int
	Commands  int
	Different int // ticks where the commands differ from the recording
}

// Replay feeds a recording to an adapter without a service or NATS, the
// local test harness of CTL-11. Each tick's commands are written to out (if
// not nil) as JSON lines and compared with the recorded reply.
func Replay(r io.Reader, factory Factory, out io.Writer) (ReplayResult, error) {
	var res ReplayResult
	var ep Episode
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	enc := json.NewEncoder(io.Discard)
	if out != nil {
		enc = json.NewEncoder(out)
	}
	for line := 1; sc.Scan(); line++ {
		var rec Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return res, fmt.Errorf("line %d: %w", line, err)
		}
		var head Envelope
		json.Unmarshal(rec.Msg, &head)
		switch head.Type {
		case TypeDescribe:
			var d Describe
			if err := json.Unmarshal(rec.Msg, &d); err != nil {
				return res, fmt.Errorf("line %d: %w", line, err)
			}
			var err error
			if ep, err = factory(&d); err != nil {
				return res, fmt.Errorf("adapter refused the run: %w", err)
			}
		case TypeTick:
			if ep == nil {
				return res, fmt.Errorf("line %d: tick before describe", line)
			}
			var t Tick
			if err := json.Unmarshal(rec.Msg, &t); err != nil {
				return res, fmt.Errorf("line %d: %w", line, err)
			}
			cmds := ep.Tick(&t)
			if cmds == nil {
				cmds = []Command{}
			}
			res.Ticks++
			res.Commands += len(cmds)
			var recorded Commands
			json.Unmarshal(rec.Reply, &recorded)
			if recorded.Commands == nil {
				recorded.Commands = []Command{}
			}
			if !reflect.DeepEqual(cmds, recorded.Commands) {
				res.Different++
			}
			enc.Encode(Commands{Type: TypeCommands, Seq: t.Seq, Commands: cmds})
		case TypeEnd:
			if ep != nil {
				var e End
				json.Unmarshal(rec.Msg, &e)
				ep.End(&e)
			}
		}
	}
	return res, sc.Err()
}

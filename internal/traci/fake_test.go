package traci

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// pipeConn returns a Conn whose peer answers each message with respond(body).
func pipeConn(t *testing.T, respond func(req []byte) []byte) (net.Conn, *Conn) {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		for {
			var hdr [4]byte
			if _, err := io.ReadFull(b, hdr[:]); err != nil {
				return
			}
			req := make([]byte, binary.BigEndian.Uint32(hdr[:])-4)
			if _, err := io.ReadFull(b, req); err != nil {
				return
			}
			body := respond(req)
			out := binary.BigEndian.AppendUint32(nil, uint32(len(body)+4))
			b.Write(append(out, body...))
		}
	}()
	t.Cleanup(func() { a.Close(); b.Close() })
	return b, &Conn{c: a, timeout: 5 * time.Second}
}

package traci

import (
	"bytes"
	"context"
	"testing"
)

func TestCommandFraming(t *testing.T) {
	short := command(0x02, []byte{1, 2, 3})
	if !bytes.Equal(short, []byte{5, 0x02, 1, 2, 3}) {
		t.Fatalf("short frame %v", short)
	}
	long := command(0xc2, make([]byte, 300))
	if long[0] != 0 || long[5] != 0xc2 || len(long) != 306 {
		t.Fatalf("long frame header %v len %d", long[:6], len(long))
	}
	if n := int(long[1])<<24 | int(long[2])<<16 | int(long[3])<<8 | int(long[4]); n != 306 {
		t.Fatalf("extended length %d", n)
	}
}

func TestValueDecoding(t *testing.T) {
	var w writer
	w.u8(TypeCompound)
	w.i32(3)
	w.typedString("abc")
	w.typedDouble(1.5)
	w.u8(TypeStringList)
	w.i32(2)
	w.str("x")
	w.str("yz")
	r := &reader{b: w.b}
	v := r.value()
	if r.err != nil || len(v.Compound) != 3 || v.Compound[0].Str != "abc" || v.Compound[1].Double != 1.5 || v.Compound[2].Strs[1] != "yz" {
		t.Fatalf("decoded %+v err %v", v, r.err)
	}
	trunc := &reader{b: []byte{TypeDouble, 1, 2}}
	trunc.value()
	if trunc.err == nil {
		t.Fatal("truncated value must error")
	}
}

func TestStatusError(t *testing.T) {
	// A fake SUMO answering with an error status must yield *Error.
	_, srv := pipeConn(t, func(req []byte) []byte {
		var w writer
		msg := "unknown object"
		body := []byte{byte(2 + 1 + 4 + len(msg)), CmdGet(DomVehicle), RTypeErr}
		w.b = body
		w.str(msg)
		return w.b
	})
	_, err := srv.Get(DomVehicle, VarSpeed, "nope")
	if e, ok := err.(*Error); !ok || e.Message != "unknown object" {
		t.Fatalf("expected traci error, got %v", err)
	}
	_ = context.Background()
}

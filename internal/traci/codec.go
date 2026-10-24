package traci

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// writer builds TraCI command content in big-endian order.
type writer struct{ b []byte }

func (w *writer) u8(v byte)     { w.b = append(w.b, v) }
func (w *writer) i32(v int32)   { w.b = binary.BigEndian.AppendUint32(w.b, uint32(v)) }
func (w *writer) f64(v float64) { w.b = binary.BigEndian.AppendUint64(w.b, math.Float64bits(v)) }
func (w *writer) str(s string)  { w.i32(int32(len(s))); w.b = append(w.b, s...) }
func (w *writer) typedString(s string) {
	w.u8(TypeString)
	w.str(s)
}
func (w *writer) typedDouble(v float64) {
	w.u8(TypeDouble)
	w.f64(v)
}
func (w *writer) typedInt(v int32) {
	w.u8(TypeInteger)
	w.i32(v)
}
func (w *writer) typedStringList(list []string) {
	w.u8(TypeStringList)
	w.i32(int32(len(list)))
	for _, s := range list {
		w.str(s)
	}
}

// command frames one command: a length byte (or 0 plus an int32 when it does
// not fit), the command ID, then the content.
func command(id byte, content []byte) []byte {
	n := 2 + len(content)
	var out []byte
	if n <= 255 {
		out = make([]byte, 0, n)
		out = append(out, byte(n), id)
	} else {
		n += 4
		out = make([]byte, 0, n)
		out = append(out, 0)
		out = binary.BigEndian.AppendUint32(out, uint32(n))
		out = append(out, id)
	}
	return append(out, content...)
}

// ErrShort is returned when a response ends unexpectedly.
var ErrShort = errors.New("traci: response truncated")

// reader decodes a TraCI response.
type reader struct {
	b   []byte
	pos int
	err error
}

func (r *reader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if r.pos+n > len(r.b) {
		r.err = ErrShort
		return false
	}
	return true
}

func (r *reader) u8() byte {
	if !r.need(1) {
		return 0
	}
	v := r.b[r.pos]
	r.pos++
	return v
}

func (r *reader) i32() int32 {
	if !r.need(4) {
		return 0
	}
	v := int32(binary.BigEndian.Uint32(r.b[r.pos:]))
	r.pos += 4
	return v
}

func (r *reader) f64() float64 {
	if !r.need(8) {
		return 0
	}
	v := math.Float64frombits(binary.BigEndian.Uint64(r.b[r.pos:]))
	r.pos += 8
	return v
}

func (r *reader) str() string {
	n := int(r.i32())
	if n < 0 || !r.need(n) {
		if r.err == nil {
			r.err = errors.New("traci: invalid string length")
		}
		return ""
	}
	s := string(r.b[r.pos : r.pos+n])
	r.pos += n
	return s
}

func (r *reader) length() int {
	n := int(r.u8())
	if n == 0 {
		return int(r.i32())
	}
	return n
}

// Value is a decoded TraCI typed value. Only the field for Type is set.
type Value struct {
	Type     byte
	Int      int32
	Double   float64
	Str      string
	Strs     []string
	X, Y     float64
	Byte     byte
	Doubles  []float64
	Compound []Value
	Color    [4]byte
	Shape    [][2]float64
}

func (v Value) String() string {
	switch v.Type {
	case TypeInteger:
		return fmt.Sprint(v.Int)
	case TypeDouble:
		return fmt.Sprint(v.Double)
	case TypeString:
		return v.Str
	case Position2D, PositionLonLat:
		return fmt.Sprintf("(%g,%g)", v.X, v.Y)
	}
	return fmt.Sprintf("value(type 0x%02x)", v.Type)
}

func (r *reader) value() Value {
	v := Value{Type: r.u8()}
	switch v.Type {
	case TypeInteger:
		v.Int = r.i32()
	case TypeDouble:
		v.Double = r.f64()
	case TypeString:
		v.Str = r.str()
	case TypeStringList:
		n := int(r.i32())
		if n < 0 || n > len(r.b) {
			r.err = errors.New("traci: invalid list length")
			return v
		}
		v.Strs = make([]string, n)
		for i := range v.Strs {
			v.Strs[i] = r.str()
		}
	case TypeUByte, TypeByte:
		v.Byte = r.u8()
	case Position2D, PositionLonLat:
		v.X, v.Y = r.f64(), r.f64()
	case Position3D:
		v.X, v.Y = r.f64(), r.f64()
		r.f64()
	case TypeDoubleList:
		n := int(r.i32())
		if n < 0 || n*8 > len(r.b) {
			r.err = errors.New("traci: invalid list length")
			return v
		}
		v.Doubles = make([]float64, n)
		for i := range v.Doubles {
			v.Doubles[i] = r.f64()
		}
	case TypeCompound:
		n := int(r.i32())
		if n < 0 || n > len(r.b) {
			r.err = errors.New("traci: invalid compound length")
			return v
		}
		v.Compound = make([]Value, n)
		for i := range v.Compound {
			v.Compound[i] = r.value()
		}
	case TypeColor:
		for i := range v.Color {
			v.Color[i] = r.u8()
		}
	case TypePolygon:
		n := int(r.u8())
		if n == 0 {
			n = int(r.i32())
		}
		v.Shape = make([][2]float64, 0, n)
		for i := 0; i < n && r.err == nil; i++ {
			v.Shape = append(v.Shape, [2]float64{r.f64(), r.f64()})
		}
	default:
		if r.err == nil {
			r.err = fmt.Errorf("traci: unsupported value type 0x%02x", v.Type)
		}
	}
	return v
}

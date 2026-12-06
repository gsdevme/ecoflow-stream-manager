package stream

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ErrWordCount reports a word slice whose length does not match the
// register's type.
var ErrWordCount = errors.New("stream: wrong word count")

// stringBytes is the byte length of a String register.
const stringBytes = 16

// Value is the decoded value of one register. Exactly one of Int, Float and
// Text is meaningful, chosen by Type.
type Value struct {
	// Type is the register type the value was decoded from.
	Type Type
	// Int holds U16, S16, U32 and S32 values.
	Int int64
	// Float holds Float32 values, widened exactly to float64. It may be NaN
	// or infinite: the device can report either.
	Float float64
	// Text holds String values, trimmed of trailing NUL and space. It is the
	// raw bytes from the device and may hold non-printable or non-UTF-8
	// bytes.
	Text string
}

// String formats the value for display. Floats use the shortest form that
// round-trips through float32, with NaN and ±Inf spelled out; text has every
// byte outside printable ASCII replaced by '?', so a hostile or corrupt
// register cannot inject control sequences into a terminal or log.
func (v Value) String() string {
	switch v.Type {
	case U16, S16, U32, S32:
		return strconv.FormatInt(v.Int, 10)
	case Float32:
		return strconv.FormatFloat(v.Float, 'f', -1, 32)
	case String:
		return sanitise(v.Text)
	}
	return ""
}

// sanitise replaces every byte outside printable ASCII with '?'.
func sanitise(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			c = '?'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// wordsFor returns the number of words a value of type t spans, or 0 for an
// unknown type.
func wordsFor(t Type) int {
	switch t {
	case U16, S16:
		return 1
	case U32, S32, Float32:
		return 2
	case String:
		return stringBytes / 2
	}
	return 0
}

// Decode interprets words, as read from register r, according to r.Type.
// Multi-word values are big-endian with the high word first, signed types
// are two's complement, Float32 is IEEE-754 and String is high byte first
// with trailing NUL and space trimmed. A NaN or infinite float decodes
// without error. Decode returns an error wrapping ErrWordCount when
// len(words) does not match the type.
func Decode(r Register, words []uint16) (Value, error) {
	want := wordsFor(r.Type)
	if want == 0 {
		return Value{}, fmt.Errorf("stream: decode %s: unknown type %v", r.Name, r.Type)
	}
	if len(words) != want {
		return Value{}, fmt.Errorf("%w: decode %s: got %d, want %d for %v", ErrWordCount, r.Name, len(words), want, r.Type)
	}
	v := Value{Type: r.Type}
	switch r.Type {
	case U16:
		v.Int = int64(words[0])
	case S16:
		v.Int = int64(int16(words[0]))
	case U32:
		v.Int = int64(join(words))
	case S32:
		v.Int = int64(int32(join(words)))
	case Float32:
		v.Float = float64(math.Float32frombits(join(words)))
	case String:
		b := make([]byte, 0, stringBytes)
		for _, w := range words {
			b = append(b, byte(w>>8), byte(w))
		}
		v.Text = strings.TrimRight(string(b), "\x00 ")
	}
	return v, nil
}

// join combines two words, high word first, into a 32-bit value.
func join(words []uint16) uint32 {
	return uint32(words[0])<<16 | uint32(words[1])
}

// split is the inverse of join.
func split(u uint32) []uint16 {
	return []uint16{uint16(u >> 16), uint16(u)}
}

// Encode returns the words that Decode turns back into v for register r. It
// exists for the mock device and tests; nothing sends its output to a real
// device. It returns an error when v.Type differs from r.Type, when an
// integer is out of range for the type, or when text is longer than sixteen
// bytes. Text is padded with NUL.
func Encode(r Register, v Value) ([]uint16, error) {
	if wordsFor(r.Type) == 0 {
		return nil, fmt.Errorf("stream: encode %s: unknown type %v", r.Name, r.Type)
	}
	if v.Type != r.Type {
		return nil, fmt.Errorf("stream: encode %s: value is %v, register is %v", r.Name, v.Type, r.Type)
	}
	switch r.Type {
	case U16:
		if v.Int < 0 || v.Int > math.MaxUint16 {
			return nil, outOfRange(r, v)
		}
		return []uint16{uint16(v.Int)}, nil
	case S16:
		if v.Int < math.MinInt16 || v.Int > math.MaxInt16 {
			return nil, outOfRange(r, v)
		}
		return []uint16{uint16(int16(v.Int))}, nil
	case U32:
		if v.Int < 0 || v.Int > math.MaxUint32 {
			return nil, outOfRange(r, v)
		}
		return split(uint32(v.Int)), nil
	case S32:
		if v.Int < math.MinInt32 || v.Int > math.MaxInt32 {
			return nil, outOfRange(r, v)
		}
		return split(uint32(int32(v.Int))), nil
	case Float32:
		return split(math.Float32bits(float32(v.Float))), nil
	}
	if len(v.Text) > stringBytes {
		return nil, fmt.Errorf("stream: encode %s: text is %d bytes, max %d", r.Name, len(v.Text), stringBytes)
	}
	b := make([]byte, stringBytes)
	copy(b, v.Text)
	words := make([]uint16, stringBytes/2)
	for i := range words {
		words[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return words, nil
}

// outOfRange reports an integer value that does not fit register r's type.
func outOfRange(r Register, v Value) error {
	return fmt.Errorf("stream: encode %s: %d out of range for %v", r.Name, v.Int, r.Type)
}

// FirmwareVersion formats the firmware_version register as four dotted
// decimal bytes, most significant first: 0x0627490C is "6.39.73.12".
func FirmwareVersion(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

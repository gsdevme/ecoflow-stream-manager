package stream

import (
	"errors"
	"fmt"
)

// ErrSpan reports a span that does not tile readable registers exactly: it
// is empty, starts or ends inside a register, covers an address that starts
// no register, or covers a write-only register.
var ErrSpan = errors.New("stream: span does not tile readable registers")

// Field is one register of a block read and its decoded value.
type Field struct {
	// Register is the catalog entry the words were decoded as.
	Register Register
	// Value is the decoded value.
	Value Value
}

// String formats the span as start and count, such as "40594x2". The label
// is left out.
func (s Span) String() string {
	return fmt.Sprintf("%dx%d", s.Start, s.Count)
}

// RegistersIn returns the registers that s covers, in address order. Each
// address the walk reaches must start a register that is not write-only,
// and the last register must end exactly at the end of s. Any other span,
// including an empty one, gives an error wrapping ErrSpan that names the span
// and the offending address.
func RegistersIn(s Span) ([]Register, error) {
	if s.Count == 0 {
		return nil, fmt.Errorf("%w: %v is empty", ErrSpan, s)
	}
	end := int(s.Start) + int(s.Count)
	var regs []Register
	for addr := int(s.Start); addr < end; {
		reg, ok := ByAddress(uint16(addr))
		if !ok {
			return nil, fmt.Errorf("%w: %v: no register starts at %d", ErrSpan, s, addr)
		}
		if reg.Access == WriteOnly {
			return nil, fmt.Errorf("%w: %v: %d is write-only", ErrSpan, s, addr)
		}
		if addr+int(reg.Words) > end {
			return nil, fmt.Errorf("%w: %v: register at %d runs past the end", ErrSpan, s, addr)
		}
		regs = append(regs, reg)
		addr += int(reg.Words)
	}
	return regs, nil
}

// DecodeSpan decodes words, as read from s in one request, into one Field per
// register in s. It checks the span first, with an error wrapping ErrSpan,
// then the word count, with an error wrapping ErrWordCount when len(words)
// is not s.Count.
func DecodeSpan(s Span, words []uint16) ([]Field, error) {
	regs, err := RegistersIn(s)
	if err != nil {
		return nil, err
	}
	if len(words) != int(s.Count) {
		return nil, fmt.Errorf("%w: decode %v: got %d words", ErrWordCount, s, len(words))
	}
	fields := make([]Field, 0, len(regs))
	off := 0
	for _, reg := range regs {
		v, err := Decode(reg, words[off:off+int(reg.Words)])
		if err != nil {
			return nil, fmt.Errorf("decode %v: %w", s, err)
		}
		fields = append(fields, Field{Register: reg, Value: v})
		off += int(reg.Words)
	}
	return fields, nil
}

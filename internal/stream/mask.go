package stream

// Masked returns v, a value decoded from register reg, with any identifier
// hidden. A non-sensitive value is returned unchanged. A sensitive String
// keeps its first four bytes (the model prefix, such as "ES22") and its
// length, with every later byte of the trimmed text replaced by 'X'. Any
// other sensitive value becomes the zero value of the register's type, which
// Encode still accepts. [Fixture.Redact] and the telemetry snapshot both
// apply this rule, so a capture file and the status page hide the same bytes.
func Masked(reg Register, v Value) Value {
	if !reg.Sensitive {
		return v
	}
	if reg.Type != String {
		return Value{Type: reg.Type}
	}
	b := []byte(v.Text)
	for i := serialPrefix; i < len(b); i++ {
		b[i] = 'X'
	}
	v.Text = string(b)
	return v
}

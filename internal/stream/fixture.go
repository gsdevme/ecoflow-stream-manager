package stream

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CatalogDate is the date of the EcoFlow register catalog the table follows.
const CatalogDate = "2026-11-16"

// ErrNotRedacted reports a fixture file that does not record redaction, so
// it may hold serial numbers or the system group ID.
var ErrNotRedacted = errors.New("stream: fixture contains unredacted identifiers")

// serialPrefix is how many leading bytes of a sensitive string survive
// redaction: the model prefix, such as "ES22".
const serialPrefix = 4

// Fixture is the JSON record of one capture: what every register and probe
// returned, raw, with the installation's topology alongside. It never holds
// the device host or port. A fixture leaves the machine only through
// [WriteFile], which redacts it first.
type Fixture struct {
	// Synthetic is true for a fixture made by hand or from the mock device.
	Synthetic bool `json:"synthetic"`
	// Redacted records that [Fixture.Redact] has run.
	Redacted bool `json:"redacted"`
	// CapturedAt is when the capture started.
	CapturedAt time.Time `json:"captured_at"`
	// CatalogDate is the catalog the capture followed; see [CatalogDate].
	CatalogDate string `json:"catalog_date"`
	// UnitID is the Modbus unit identifier used.
	UnitID uint8 `json:"unit_id"`
	// PaceMS is the pause between reads, in milliseconds.
	PaceMS int64 `json:"pace_ms"`
	// Topology is the installation the capture saw.
	Topology Topology `json:"topology"`
	// Facts are decoded model-independent values.
	Facts Facts `json:"facts"`
	// Registers holds one read per catalog register, in capture order.
	Registers []Read `json:"registers"`
	// Blocks holds the contiguous-run reads.
	Blocks []Probe `json:"blocks"`
	// Gaps holds the reads that bridge undocumented gaps.
	Gaps []Probe `json:"gaps"`
	// SunSpec holds the SunSpec marker probes.
	SunSpec []Probe `json:"sunspec"`
	// Connections holds the second-connection probes.
	Connections []Probe `json:"connections"`
}

// Topology is the installation as the capture read it first. A nil field
// means that read failed.
type Topology struct {
	// SystemDeviceCount is register 44097.
	SystemDeviceCount *uint16 `json:"system_device_count"`
	// MasterFlag is register 44098.
	MasterFlag *uint16 `json:"master_flag"`
	// OnlineDeviceCount is register 44099.
	OnlineDeviceCount *uint16 `json:"online_device_count"`
	// OnlinePackCount is register 42081.
	OnlinePackCount *uint16 `json:"online_pack_count"`
	// Error describes the first failed topology read, if any.
	Error string `json:"error,omitempty"`
}

// Facts are decoded values that do not depend on the register map being
// right for this model.
type Facts struct {
	// FirmwareVersion is the dotted firmware version, or "" if unread.
	FirmwareVersion string `json:"firmware_version,omitempty"`
	// PhaseType is the phase type register, or nil if unread.
	PhaseType *uint16 `json:"phase_type,omitempty"`
}

// Read is the outcome of reading one register at exactly its width. A
// successful read has Words; a failed one has Exception or Error.
type Read struct {
	// Name is the register's table name.
	Name string `json:"name"`
	// Address is the register's catalog address.
	Address uint16 `json:"address"`
	// Words are the raw words as hex strings, such as "0x436A".
	Words []string `json:"words,omitempty"`
	// Exception is the Modbus exception code, or 0.
	Exception uint8 `json:"exception,omitempty"`
	// Error is transport or protocol error text, or "".
	Error string `json:"error,omitempty"`
	// DurationMS is the round-trip time in milliseconds.
	DurationMS int64 `json:"duration_ms"`
}

// Probe is the outcome of one exploratory read: a block, a gap, a SunSpec
// marker or a second connection. Only SunSpec probes keep their words.
type Probe struct {
	// Label names the probe.
	Label string `json:"label"`
	// Start is the first address read.
	Start uint16 `json:"start"`
	// Count is the number of words requested.
	Count uint16 `json:"count"`
	// OK is true when the read succeeded.
	OK bool `json:"ok"`
	// Words are the raw words as hex strings, for SunSpec probes only.
	Words []string `json:"words,omitempty"`
	// Exception is the Modbus exception code, or 0.
	Exception uint8 `json:"exception,omitempty"`
	// Error is transport or protocol error text, or "".
	Error string `json:"error,omitempty"`
	// DurationMS is the round-trip time in milliseconds.
	DurationMS int64 `json:"duration_ms"`
}

// Raw returns the read's words parsed from hex. It returns false when the
// read failed, holds no words, or any word is not "0x" followed by one to
// four hex digits, as a hand-edited fixture might.
func (r Read) Raw() ([]uint16, bool) {
	if r.Exception != 0 || r.Error != "" {
		return nil, false
	}
	return parseWords(r.Words)
}

// parseWords parses hex word strings, returning false if there are none or
// any is malformed.
func parseWords(ss []string) ([]uint16, bool) {
	if len(ss) == 0 {
		return nil, false
	}
	words := make([]uint16, len(ss))
	for i, s := range ss {
		digits, ok := strings.CutPrefix(s, "0x")
		if !ok || len(digits) == 0 || len(digits) > 4 {
			return nil, false
		}
		w, err := strconv.ParseUint(digits, 16, 16)
		if err != nil {
			return nil, false
		}
		words[i] = uint16(w)
	}
	return words, true
}

// formatWords formats words as fixture hex strings.
func formatWords(words []uint16) []string {
	ss := make([]string, len(words))
	for i, w := range words {
		ss[i] = fmt.Sprintf("0x%04X", w)
	}
	return ss
}

// Redact masks every sensitive identifier in f and sets Redacted. A
// sensitive String register keeps its first four bytes and its decoded
// length, with every later byte replaced by 'X'; any other sensitive
// register becomes zero. Words that touch a sensitive register but cannot be
// masked in place — malformed, the wrong width, or under a sensitive name at
// the wrong address — are dropped. Block, gap and connection probes lose
// their words, as do SunSpec probes that overlap a sensitive register.
// Failed reads without words are left as they are; a failed read that still
// carries words is masked like any other. Redact is idempotent.
func (f *Fixture) Redact() {
	for i := range f.Registers {
		redactRead(&f.Registers[i])
	}
	for _, probes := range [][]Probe{f.Blocks, f.Gaps, f.Connections} {
		for i := range probes {
			probes[i].Words = nil
		}
	}
	for i := range f.SunSpec {
		p := &f.SunSpec[i]
		if touchesSensitive(p.Start, max(int(p.Count), len(p.Words))) {
			p.Words = nil
		}
	}
	f.Redacted = true
}

// redactRead masks r in place if its words cover a sensitive register.
func redactRead(r *Read) {
	if len(r.Words) == 0 {
		return
	}
	reg, named := ByName(r.Name)
	named = named && reg.Sensitive
	if !named && !touchesSensitive(r.Address, len(r.Words)) {
		return
	}
	if !named {
		reg, _ = ByAddress(r.Address)
	}
	words, ok := parseWords(r.Words)
	if !ok || !reg.Sensitive || r.Address != reg.Address || len(words) != int(reg.Words) {
		r.Words = nil
		return
	}
	masked, err := mask(reg, words)
	if err != nil {
		r.Words = nil
		return
	}
	r.Words = formatWords(masked)
}

// mask returns the redacted form of words read from sensitive register reg.
func mask(reg Register, words []uint16) ([]uint16, error) {
	if reg.Type != String {
		return make([]uint16, len(words)), nil
	}
	v, err := Decode(reg, words)
	if err != nil {
		return nil, err
	}
	b := []byte(v.Text)
	for i := serialPrefix; i < len(b); i++ {
		b[i] = 'X'
	}
	v.Text = string(b)
	return Encode(reg, v)
}

// touchesSensitive reports whether the n words starting at addr overlap any
// sensitive register.
func touchesSensitive(addr uint16, n int) bool {
	start, end := int(addr), int(addr)+n
	for reg := range All() {
		if reg.Sensitive && start < int(reg.Address)+int(reg.Words) && int(reg.Address) < end {
			return true
		}
	}
	return false
}

// WordMap returns address → word for every successful register read, each
// multi-word register contributing one entry per word.
func (f *Fixture) WordMap() map[uint16]uint16 {
	m := make(map[uint16]uint16)
	for _, r := range f.Registers {
		words, ok := r.Raw()
		if !ok {
			continue
		}
		for i, w := range words {
			m[r.Address+uint16(i)] = w
		}
	}
	return m
}

// WriteFile redacts f in place, then writes it as indented JSON to path
// atomically: to a temporary file in the same directory, synced, then
// renamed over path. On any error the temporary file is removed and an
// existing file at path is left untouched. The directory must exist.
func WriteFile(path string, f *Fixture) (err error) {
	if f == nil {
		return fmt.Errorf("stream: write fixture %s: nil fixture", path)
	}
	f.Redact()
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	if err = tmp.Chmod(0o644); err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("stream: write fixture %s: %w", path, err)
	}
	return nil
}

// ReadFile reads the fixture at path. It returns an error wrapping
// [ErrNotRedacted] if the file does not record redaction.
func ReadFile(path string) (*Fixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("stream: read fixture: %w", err)
	}
	var f Fixture
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("stream: read fixture %s: %w", path, err)
	}
	if !f.Redacted {
		return nil, fmt.Errorf("%w: %s", ErrNotRedacted, path)
	}
	return &f, nil
}

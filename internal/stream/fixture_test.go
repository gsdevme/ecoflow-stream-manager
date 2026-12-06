package stream

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// mustRegister returns the table entry called name or fails the test.
func mustRegister(t *testing.T, name string) Register {
	t.Helper()
	r, ok := ByName(name)
	if !ok {
		t.Fatalf("no register %q", name)
	}
	return r
}

// hexWords formats words the way a fixture stores them.
func hexWords(words []uint16) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = fmt.Sprintf("0x%04X", w)
	}
	return out
}

// textRead returns a successful read of String register name holding text.
func textRead(t *testing.T, name, text string) Read {
	t.Helper()
	r := mustRegister(t, name)
	words, err := Encode(r, Value{Type: String, Text: text})
	if err != nil {
		t.Fatalf("encode %s: %v", name, err)
	}
	return Read{Name: r.Name, Address: r.Address, Words: hexWords(words), DurationMS: 12}
}

// wordsRead returns a successful read of register name holding words.
func wordsRead(t *testing.T, name string, words ...uint16) Read {
	t.Helper()
	r := mustRegister(t, name)
	return Read{Name: r.Name, Address: r.Address, Words: hexWords(words), DurationMS: 9}
}

// findRead returns the read called name in f or fails the test.
func findRead(t *testing.T, f *Fixture, name string) Read {
	t.Helper()
	i := slices.IndexFunc(f.Registers, func(r Read) bool { return r.Name == name })
	if i < 0 {
		t.Fatalf("fixture has no read %q", name)
	}
	return f.Registers[i]
}

// decodeRead decodes the read called name in f or fails the test.
func decodeRead(t *testing.T, f *Fixture, name string) Value {
	t.Helper()
	rd := findRead(t, f, name)
	words, ok := rd.Raw()
	if !ok {
		t.Fatalf("read %q has no usable words: %+v", name, rd)
	}
	v, err := Decode(mustRegister(t, name), words)
	if err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return v
}

func ptr[T any](v T) *T { return &v }

// sampleFixture returns an unredacted fixture with every section populated.
func sampleFixture(t *testing.T) *Fixture {
	t.Helper()
	return &Fixture{
		CapturedAt:  time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC),
		CatalogDate: CatalogDate,
		UnitID:      1,
		PaceMS:      100,
		Topology: Topology{
			SystemDeviceCount: ptr[uint16](1),
			MasterFlag:        ptr[uint16](1),
			OnlineDeviceCount: ptr[uint16](1),
			OnlinePackCount:   ptr[uint16](1),
		},
		Facts: Facts{FirmwareVersion: "6.39.73.12", PhaseType: ptr[uint16](1)},
		Registers: []Read{
			textRead(t, "serial_number", "ES22ABCDEFGH"),
			textRead(t, "manufacturer", "EcoFlow"),
			wordsRead(t, "grid_power", 0x436A, 0x0000),
			wordsRead(t, "system_group_id", 0x1234, 0x5678),
			textRead(t, "pack1_serial_number", "P101ZZZZ9999"),
			{Name: "pack2_serial_number", Address: AddrPack2SerialNumber, Exception: 2, DurationMS: 7},
		},
		Blocks:      []Probe{{Label: "identity", Start: 40002, Count: 21, OK: true, DurationMS: 30}},
		Gaps:        []Probe{{Label: "gap_40514_40527", Start: 40514, Count: 14, Exception: 2, DurationMS: 8}},
		SunSpec:     []Probe{{Label: "sunspec_40000", Start: 40000, Count: 1, OK: true, Words: []string{"0x5375"}, DurationMS: 5}},
		Connections: []Probe{{Label: "second_connection", Start: 40002, Count: 1, Error: "connection refused", DurationMS: 3}},
	}
}

// cloneFixture deep-copies f through JSON so later mutation of either side
// cannot affect the other.
func cloneFixture(t *testing.T, f *Fixture) *Fixture {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out Fixture
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &out
}

func TestRedactMasksSerials(t *testing.T) {
	f := sampleFixture(t)
	f.Redact()

	if !f.Redacted {
		t.Error("Redacted = false after Redact")
	}
	for name, want := range map[string]string{
		"serial_number":       "ES22XXXXXXXX",
		"pack1_serial_number": "P101XXXXXXXX",
		"manufacturer":        "EcoFlow",
	} {
		if got := decodeRead(t, f, name).Text; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := decodeRead(t, f, "system_group_id").Int; got != 0 {
		t.Errorf("system_group_id = %d, want 0", got)
	}
	if got, want := findRead(t, f, "system_group_id").Words, []string{"0x0000", "0x0000"}; !slices.Equal(got, want) {
		t.Errorf("system_group_id words = %v, want %v", got, want)
	}
	if got := decodeRead(t, f, "grid_power").Float; got != 234 {
		t.Errorf("grid_power = %v, want 234 (unchanged)", got)
	}
}

func TestRedactMasksEveryByteAfterPrefix(t *testing.T) {
	r := mustRegister(t, "serial_number")
	raw := []byte("ES22AB\x00CD\x01\xffGH\x00  ")
	raw = append(raw, make([]byte, stringBytes-len(raw))...)
	words := make([]uint16, stringBytes/2)
	for i := range words {
		words[i] = uint16(raw[2*i])<<8 | uint16(raw[2*i+1])
	}
	f := &Fixture{Registers: []Read{{Name: r.Name, Address: r.Address, Words: hexWords(words)}}}

	f.Redact()

	got, ok := f.Registers[0].Raw()
	if !ok {
		t.Fatalf("Raw failed after Redact: %+v", f.Registers[0])
	}
	want, err := Encode(r, Value{Type: String, Text: "ES22XXXXXXXXX"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("words = %04X, want %04X", got, want)
	}
}

func TestRedactIsIdempotent(t *testing.T) {
	f := sampleFixture(t)
	f.Redact()
	once := cloneFixture(t, f)
	f.Redact()
	if !reflect.DeepEqual(f, once) {
		t.Errorf("second Redact changed the fixture:\n got %+v\nwant %+v", f, once)
	}
}

func TestRedactShortSerial(t *testing.T) {
	f := &Fixture{Registers: []Read{textRead(t, "serial_number", "ES2")}}
	f.Redact()
	if got := decodeRead(t, f, "serial_number").Text; got != "ES2" {
		t.Errorf("serial_number = %q, want %q", got, "ES2")
	}
}

func TestRedactLeavesFailedReads(t *testing.T) {
	failed := []Read{
		{Name: "serial_number", Address: AddrSerialNumber, Exception: 2, DurationMS: 4},
		{Name: "system_group_id", Address: AddrSystemGroupID, Error: "i/o timeout", DurationMS: 1000},
	}
	f := &Fixture{Registers: slices.Clone(failed)}
	f.Redact()
	if !slices.EqualFunc(f.Registers, failed, func(a, b Read) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("failed reads changed: got %+v, want %+v", f.Registers, failed)
	}
}

func TestRedactMasksFailedReadWithWords(t *testing.T) {
	rd := textRead(t, "serial_number", "ES22ABCDEFGH")
	rd.Exception = 2
	f := &Fixture{Registers: []Read{rd}}
	f.Redact()
	assertSerialText(t, f.Registers[0], "ES22XXXXXXXX")
}

func TestRedactMasksByAddress(t *testing.T) {
	f := &Fixture{Registers: []Read{{
		Name: "x", Address: AddrSerialNumber, Words: textRead(t, "serial_number", "ES22ABCDEFGH").Words,
	}}}
	f.Redact()
	assertSerialText(t, f.Registers[0], "ES22XXXXXXXX")
}

// assertSerialText decodes rd's words as the serial_number register,
// whatever rd's name or outcome, and fails the test unless they read want.
func assertSerialText(t *testing.T, rd Read, want string) {
	t.Helper()
	words, ok := parseWords(rd.Words)
	if !ok {
		t.Fatalf("words %v do not parse", rd.Words)
	}
	v, err := Decode(mustRegister(t, "serial_number"), words)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if v.Text != want {
		t.Errorf("serial text = %q, want %q", v.Text, want)
	}
}

func TestRedactDropsWordsItCannotMask(t *testing.T) {
	tests := map[string]Read{
		"malformed serial words": {Name: "serial_number", Address: AddrSerialNumber, Words: []string{"ES22", "ABCD"}},
		"sensitive name at wrong address": {
			Name: "serial_number", Address: 100, Words: textRead(t, "serial_number", "ES22ABCDEFGH").Words,
		},
		"wrong width over serial": {
			Name: "phase_type", Address: AddrPhaseType, Words: hexWords(make([]uint16, 10)),
		},
	}
	for name, rd := range tests {
		t.Run(name, func(t *testing.T) {
			f := &Fixture{Registers: []Read{rd}}
			f.Redact()
			if got := f.Registers[0].Words; got != nil {
				t.Errorf("Words = %v, want nil", got)
			}
		})
	}
}

func TestRedactDropsProbeWords(t *testing.T) {
	words := textRead(t, "serial_number", "ES22ABCDEFGH").Words
	f := &Fixture{
		Blocks:      []Probe{{Label: "b", Start: AddrSerialNumber, Count: 8, OK: true, Words: words}},
		Gaps:        []Probe{{Label: "g", Start: AddrSerialNumber, Count: 8, OK: true, Words: words}},
		Connections: []Probe{{Label: "c", Start: AddrSerialNumber, Count: 8, OK: true, Words: words}},
		SunSpec: []Probe{
			{Label: "s", Start: AddrSerialNumber, Count: 8, OK: true, Words: words},
			{Label: "sunspec_40000", Start: 40000, Count: 1, OK: true, Words: []string{"0x5375"}},
		},
	}
	f.Redact()
	for _, p := range slices.Concat(f.Blocks, f.Gaps, f.Connections, f.SunSpec[:1]) {
		if p.Words != nil {
			t.Errorf("probe %s Words = %v, want nil", p.Label, p.Words)
		}
	}
	if got := f.SunSpec[1].Words; !slices.Equal(got, []string{"0x5375"}) {
		t.Errorf("sunspec_40000 Words = %v, want [0x5375]", got)
	}
}

func TestRawRejectsMalformedWords(t *testing.T) {
	tests := map[string]Read{
		"no words":     {Name: "grid_power"},
		"exception":    {Name: "grid_power", Words: []string{"0x0001"}, Exception: 2},
		"error":        {Name: "grid_power", Words: []string{"0x0001"}, Error: "timeout"},
		"no prefix":    {Name: "grid_power", Words: []string{"436A"}},
		"not hex":      {Name: "grid_power", Words: []string{"0xZZZZ"}},
		"too wide":     {Name: "grid_power", Words: []string{"0x10000"}},
		"prefix only":  {Name: "grid_power", Words: []string{"0x"}},
		"signed":       {Name: "grid_power", Words: []string{"0x-1"}},
		"one bad word": {Name: "grid_power", Words: []string{"0x0001", "nope"}},
	}
	for name, rd := range tests {
		t.Run(name, func(t *testing.T) {
			if words, ok := rd.Raw(); ok {
				t.Errorf("Raw() = %v, true; want false", words)
			}
		})
	}
}

func TestRawParsesWords(t *testing.T) {
	rd := Read{Words: []string{"0x436A", "0x00ff"}}
	got, ok := rd.Raw()
	if !ok || !slices.Equal(got, []uint16{0x436A, 0x00FF}) {
		t.Errorf("Raw() = %04X, %v; want [436A 00FF], true", got, ok)
	}
}

func TestWriteFileRedactsAndRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	f := sampleFixture(t)
	want := cloneFixture(t, f)
	want.Redact()

	if err := WriteFile(path, f); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{[]byte("ABCDEFGH"), []byte("ZZZZ9999")} {
		if bytes.Contains(raw, secret) {
			t.Errorf("file contains %q", secret)
		}
	}
	secretWords := slices.Concat(
		textRead(t, "serial_number", "ES22ABCDEFGH").Words[2:6],
		textRead(t, "pack1_serial_number", "P101ZZZZ9999").Words[2:6],
		hexWords([]uint16{0x1234, 0x5678}),
	)
	for _, w := range secretWords {
		if bytes.Contains(raw, []byte(`"`+w+`"`)) {
			t.Errorf("file contains sensitive word %s", w)
		}
	}

	got, err := ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
	assertNoTemp(t, filepath.Dir(path))
}

func TestWriteFileReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, sampleFixture(t)); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := ReadFile(path); err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	assertNoTemp(t, filepath.Dir(path))
}

func TestWriteFileMissingDir(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "missing", "capture.json")

	if err := WriteFile(path, sampleFixture(t)); err == nil {
		t.Fatal("WriteFile succeeded into a missing directory")
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("directory was created or stat failed oddly: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("root has entries %v, want none", entries)
	}
}

func TestWriteFileKeepsExistingOnFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "capture.json")
	old := []byte(`{"redacted": true, "catalog_date": "old"}`)
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if err := WriteFile(path, sampleFixture(t)); err == nil {
		t.Fatal("WriteFile succeeded into a read-only directory")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, old) {
		t.Errorf("existing file changed to %q", got)
	}
	assertNoTemp(t, dir)
}

func TestWriteFileRemovesTempWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capture.json")
	if err := os.MkdirAll(filepath.Join(path, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(path, sampleFixture(t)); err == nil {
		t.Fatal("WriteFile succeeded over a non-empty directory")
	}
	if _, err := os.Stat(filepath.Join(path, "occupied")); err != nil {
		t.Errorf("existing directory at path disturbed: %v", err)
	}
	assertNoTemp(t, dir)
}

func TestWriteFileNil(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFile(filepath.Join(dir, "capture.json"), nil); err == nil {
		t.Error("WriteFile(nil) succeeded")
	}
	assertNoTemp(t, dir)
}

// assertNoTemp fails the test if dir holds anything but capture.json.
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "capture.json" {
			t.Errorf("unexpected file %s left in %s", e.Name(), dir)
		}
	}
}

func TestReadFileRejectsUnredacted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	body := `{"synthetic": true, "redacted": false, "catalog_date": "2026-11-16", "registers": []}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := ReadFile(path)
	if !errors.Is(err, ErrNotRedacted) {
		t.Errorf("ReadFile error = %v, want ErrNotRedacted", err)
	}
	if f != nil {
		t.Errorf("ReadFile returned a fixture %+v alongside the error", f)
	}
}

func TestReadFileRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(path); err == nil {
		t.Error("ReadFile accepted invalid JSON")
	}
}

func TestFixtureJSONHasNoHostField(t *testing.T) {
	b, err := json.Marshal(sampleFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	collectKeys(doc, keys)
	for _, banned := range []string{"host", "addr", "address_host", "port"} {
		if keys[banned] {
			t.Errorf("fixture JSON has key %q", banned)
		}
	}
	for _, want := range []string{"captured_at", "catalog_date", "system_device_count", "online_pack_count", "firmware_version", "words", "duration_ms", "sunspec"} {
		if !keys[want] {
			t.Errorf("fixture JSON lacks key %q", want)
		}
	}
}

// collectKeys records every object key in v, at any depth, into keys.
func collectKeys(v any, keys map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			keys[k] = true
			collectKeys(child, keys)
		}
	case []any:
		for _, child := range v {
			collectKeys(child, keys)
		}
	}
}

func TestWordMap(t *testing.T) {
	f := &Fixture{Registers: []Read{
		wordsRead(t, "grid_power", 0x436A, 0x8000),
		{Name: "pv_power", Address: AddrPVPower, Exception: 2},
		{Name: "battery_power", Address: AddrBatteryPower, Words: []string{"bad", "0x0001"}},
	}}
	want := map[uint16]uint16{40521: 0x436A, 40522: 0x8000}
	if got := f.WordMap(); !reflect.DeepEqual(got, want) {
		t.Errorf("WordMap() = %v, want %v", got, want)
	}
}

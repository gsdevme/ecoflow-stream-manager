package stream

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// WriteSummary writes a plain-text report of f for the owner: a header, the
// topology and facts, one line per register read, each probe's outcome and
// the answers to the capture's open questions. It works on a redacted
// fixture and prints only what the fixture holds, so masked serials stay
// masked. Register values are formatted with [Value.String] and every other
// text from the fixture has non-printable bytes replaced by '?', so the
// output holds no control character other than '\n'.
func WriteSummary(w io.Writer, f *Fixture) error {
	if f == nil {
		return errors.New("stream: write summary: nil fixture")
	}
	var b strings.Builder
	writeHeader(&b, f)
	writeRegisters(&b, f)
	writeProbes(&b, f)
	writeAnswers(&b, f)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("stream: write summary: %w", err)
	}
	return nil
}

// writeHeader writes the capture line, the topology and the facts.
func writeHeader(b *strings.Builder, f *Fixture) {
	fmt.Fprintf(b, "Capture %s, catalog %s, unit %d, pace %d ms",
		f.CapturedAt.UTC().Format(time.RFC3339), sanitise(f.CatalogDate), f.UnitID, f.PaceMS)
	if f.Redacted {
		b.WriteString(", redacted")
	}
	if f.Synthetic {
		b.WriteString(", SYNTHETIC")
	}
	b.WriteString("\n")

	tp := f.Topology
	fmt.Fprintf(b, "Topology: system devices %s, master flag %s, online devices %s, online packs %s\n",
		optional(tp.SystemDeviceCount), optional(tp.MasterFlag), optional(tp.OnlineDeviceCount), optional(tp.OnlinePackCount))
	if tp.Error != "" {
		fmt.Fprintf(b, "Topology error: %s\n", sanitise(tp.Error))
	}
	firmware := "unread"
	if f.Facts.FirmwareVersion != "" {
		firmware = sanitise(f.Facts.FirmwareVersion)
	}
	fmt.Fprintf(b, "Facts: firmware %s, phase type %s\n", firmware, optional(f.Facts.PhaseType))
}

// writeRegisters writes one line per register read: address, name, and the
// decoded value with its unit or the failure.
func writeRegisters(b *strings.Builder, f *Fixture) {
	fmt.Fprintf(b, "\nRegisters (%d of %d read)\n", f.Successes(), len(f.Registers))
	for _, rd := range f.Registers {
		fmt.Fprintf(b, "  %5d  %-24s  %s\n", rd.Address, sanitise(rd.Name), readOutcome(rd))
	}
}

// writeProbes writes the outcome of every block, gap, SunSpec and
// connection probe.
func writeProbes(b *strings.Builder, f *Fixture) {
	sections := []struct {
		title  string
		probes []Probe
	}{
		{"Blocks", f.Blocks},
		{"Gaps", f.Gaps},
		{"SunSpec", f.SunSpec},
		{"Connections", f.Connections},
	}
	for _, s := range sections {
		if len(s.probes) == 0 {
			continue
		}
		fmt.Fprintf(b, "\n%s\n", s.title)
		for _, p := range s.probes {
			fmt.Fprintf(b, "  %s: %s, %d ms\n", probeName(p), probeOutcome(p), p.DurationMS)
		}
	}
}

// writeAnswers writes the "Open questions" section, one line per question
// the capture answers.
func writeAnswers(b *strings.Builder, f *Fixture) {
	b.WriteString("\nOpen questions\n")
	answer := func(q, a string) { fmt.Fprintf(b, "  %s: %s\n", q, a) }

	answer("Address as-is", namedOutcomes(f, "grid_power", "system_soc"))
	answer("PV registers present", namedOutcomes(f, "pv_power", "pv1_power", "pv2_power", "pv3_power", "pv4_power"))
	answer("Phase type", optional(f.Facts.PhaseType)+" (catalog: 1 three-phase, 2 single-phase)")
	answer("Block reads accepted", accepted(f.Blocks))
	answer("Gap reads accepted", accepted(f.Gaps))
	answer("String decoding", stringDecoding(f))
	answer("SunSpec answered", sunSpecAnswered(f.SunSpec))
	answer("Slowest read", slowest(f))
	if len(f.Connections) > 0 {
		answer("Second connection", secondConnection(f.Connections[0]))
	}
}

// readOutcome formats one register read: its value and unit (text quoted,
// so an empty string still shows), the exception,
// the error, or a note that no words were kept, as after redaction drops
// words it cannot mask.
func readOutcome(rd Read) string {
	switch {
	case rd.Exception != 0:
		return fmt.Sprintf("exception %d", rd.Exception)
	case rd.Error != "":
		return "error: " + sanitise(rd.Error)
	case len(rd.Words) == 0:
		return "no words recorded"
	}
	v, ok := decodedValue(rd)
	if !ok {
		return "undecodable words"
	}
	reg, _ := ByName(rd.Name)
	if v.Type == String {
		return fmt.Sprintf("%q", v.String())
	}
	if reg.Unit == "" {
		return v.String()
	}
	return v.String() + " " + reg.Unit
}

// readNamed returns the read of the register called name, if f has one.
func (f *Fixture) readNamed(name string) (Read, bool) {
	for _, rd := range f.Registers {
		if rd.Name == name {
			return rd, true
		}
	}
	return Read{}, false
}

// namedOutcomes formats the outcome of each named register read.
func namedOutcomes(f *Fixture, names ...string) string {
	parts := make([]string, len(names))
	for i, name := range names {
		rd, ok := f.readNamed(name)
		if !ok {
			parts[i] = name + " not read"
			continue
		}
		parts[i] = name + " " + readOutcome(rd)
	}
	return strings.Join(parts, ", ")
}

// stringDecoding shows the manufacturer text as decoded, to judge the byte
// order of string registers.
func stringDecoding(f *Fixture) string {
	rd, ok := f.readNamed("manufacturer")
	if !ok {
		return "manufacturer not read"
	}
	return "manufacturer " + readOutcome(rd)
}

// probeName identifies a probe by label, start address and count.
func probeName(p Probe) string {
	return fmt.Sprintf("%s %d x%d", sanitise(p.Label), p.Start, p.Count)
}

// probeOutcome formats a probe's result, with the words of a successful
// probe that kept them.
func probeOutcome(p Probe) string {
	switch {
	case p.Exception != 0:
		return fmt.Sprintf("exception %d", p.Exception)
	case p.Error != "":
		return "error: " + sanitise(p.Error)
	case !p.OK:
		return "failed"
	}
	words, ok := parseWords(p.Words)
	if !ok {
		return "ok"
	}
	return "ok " + strings.Join(formatWords(words), " ")
}

// accepted counts the probes that succeeded, as "n of m".
func accepted(probes []Probe) string {
	n := 0
	for _, p := range probes {
		if p.OK {
			n++
		}
	}
	return fmt.Sprintf("%d of %d", n, len(probes))
}

// sunSpecAnswered lists the SunSpec addresses that answered, or "none".
func sunSpecAnswered(probes []Probe) string {
	var addrs []string
	for _, p := range probes {
		if p.OK {
			addrs = append(addrs, fmt.Sprint(p.Start))
		}
	}
	if len(addrs) == 0 {
		return "none"
	}
	return strings.Join(addrs, ", ")
}

// slowest names the longest read on the capture connection: registers,
// blocks, gaps and SunSpec probes.
func slowest(f *Fixture) string {
	var (
		worst int64 = -1
		name  string
	)
	for _, rd := range f.Registers {
		if rd.DurationMS > worst {
			worst, name = rd.DurationMS, sanitise(rd.Name)
		}
	}
	for _, probes := range [][]Probe{f.Blocks, f.Gaps, f.SunSpec} {
		for _, p := range probes {
			if p.DurationMS > worst {
				worst, name = p.DurationMS, probeName(p)
			}
		}
	}
	if worst < 0 {
		return "no reads"
	}
	return fmt.Sprintf("%d ms (%s)", worst, name)
}

// secondConnection says whether the second-connection probe was accepted.
func secondConnection(p Probe) string {
	if p.OK {
		return "accepted"
	}
	return "refused: " + probeOutcome(p)
}

// optional formats a register value that may be unread.
func optional(p *uint16) string {
	if p == nil {
		return "unread"
	}
	return fmt.Sprint(*p)
}

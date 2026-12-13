// The plan model and its strict parsing: the wire types, the decoder options,
// the mapping of decoder errors to fixed reasons, and the validation rules
// applied in order to a command or a recovered plan document.

package control

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"
)

// Mode is the direction of a window.
type Mode string

// The two window modes.
const (
	Charge    Mode = "charge"
	Discharge Mode = "discharge"
)

// Window is one validated window of a plan, in UTC.
type Window struct {
	Mode   Mode
	PowerW int // rounded, non-negative
	From   time.Time
	Until  time.Time
	ID     uint64 // revision<<8 | (index+1), assigned by the Store
}

// TargetW is +PowerW for Charge and -PowerW for Discharge. The power is
// within the caps, which are far inside the int16 range.
func (w Window) TargetW() int16 {
	if w.Mode == Discharge {
		return int16(-w.PowerW)
	}
	return int16(w.PowerW)
}

// Source says where the current plan came from.
type Source string

// The plan sources.
const (
	SourceNone      Source = "none"
	SourceCommand   Source = "command"
	SourceRecovered Source = "recovered"
)

// Plan is an accepted plan. The Store never modifies one after swapping it
// in.
type Plan struct {
	Revision   uint64
	AcceptedAt time.Time
	Source     Source
	Windows    []Window // sorted by From
}

// Limits are the bounds a plan is validated against.
type Limits struct {
	MaxChargeW, MaxDischargeW int
	MaxWindows                int           // 48
	Horizon                   time.Duration // 48 h
	MinWindow                 time.Duration // 60 s
	StepW                     int           // 50
	MaxPayload                int           // 16384
}

// DefaultLimits returns the fixed limits with the configured power caps.
func DefaultLimits(maxChargeW, maxDischargeW int) Limits {
	return Limits{
		MaxChargeW:    maxChargeW,
		MaxDischargeW: maxDischargeW,
		MaxWindows:    48,
		Horizon:       48 * time.Hour,
		MinWindow:     60 * time.Second,
		StepW:         50,
		MaxPayload:    16384,
	}
}

// Rejection is a validation failure; its Reason is the fixed text of the
// rule that failed, at most 200 runes.
type Rejection struct {
	At     time.Time
	Reason string
}

// Error returns the reason.
func (r *Rejection) Error() string { return r.Reason }

const (
	maxQuoted = 40
	maxReason = 200
)

// wirePlan is a command as sent. A nil Windows is absent or null.
type wirePlan struct {
	Windows *[]wireWindow `json:"windows"`
}

// wireWindow is one window as sent. Nil pointers and a nil or null Power are
// absent members; Power stays raw so its shape gets a fixed reason.
type wireWindow struct {
	Mode  *string        `json:"mode"`
	Power jsontext.Value `json:"power"`
	From  *string        `json:"from"`
	Until *string        `json:"until"`
}

// ParseCommand validates a plan command against the rules in order and
// returns its kept windows, sorted, rounded and in UTC with their times
// truncated to the whole second; an empty, non-nil slice cancels. The error is a *Rejection.
func ParseCommand(payload []byte, now time.Time, l Limits) ([]Window, error) {
	ws, _, r := parseCommand(payload, now, l)
	if r != nil {
		return nil, r
	}
	return ws, nil
}

// ParseRecovered validates a retained plan state document: the top level
// may carry any members, of which only windows is read, and the windows are
// then validated as a command's. The error is a *Rejection.
func ParseRecovered(payload []byte, now time.Time, l Limits) ([]Window, error) {
	ws, _, r := parseRecovered(payload, now, l)
	if r != nil {
		return nil, r
	}
	return ws, nil
}

// parseCommand is ParseCommand that also returns the valid windows it
// dropped for ending within MinWindow of now.
func parseCommand(payload []byte, now time.Time, l Limits) (kept, ending []Window, r *Rejection) {
	if len(payload) > l.MaxPayload {
		return nil, nil, reject(now, "plan larger than %d bytes", l.MaxPayload)
	}
	var w wirePlan
	if err := decodeStrict(payload, &w); err != nil {
		return nil, nil, reject(now, "%s", decodeReason(err, ""))
	}
	if w.Windows == nil {
		return nil, nil, reject(now, `missing "windows"`)
	}
	return validate(*w.Windows, now, l)
}

// parseRecovered decodes in two steps because RejectUnknownMembers applies
// to the whole value: the top level into a map with the strict options, then
// the windows member alone into the strict wire type. Like parseCommand it
// also returns the windows dropped for ending within MinWindow.
func parseRecovered(payload []byte, now time.Time, l Limits) (kept, ending []Window, r *Rejection) {
	if len(payload) > l.MaxPayload {
		return nil, nil, reject(now, "plan larger than %d bytes", l.MaxPayload)
	}
	var top map[string]jsontext.Value
	if err := decodeStrict(payload, &top); err != nil {
		return nil, nil, reject(now, "%s", decodeReason(err, ""))
	}
	raw, ok := top["windows"]
	if !ok || !present(raw) {
		return nil, nil, reject(now, `missing "windows"`)
	}
	var ws []wireWindow
	if err := unmarshalStrict(raw, &ws); err != nil {
		return nil, nil, reject(now, "%s", decodeReason(err, "/windows"))
	}
	return validate(ws, now, l)
}

// unmarshalStrict decodes with the plan's options. The last three are v2's
// defaults, passed so the intent is in the code.
func unmarshalStrict(in []byte, out any) error {
	return json.Unmarshal(in, out,
		json.RejectUnknownMembers(true),
		json.MatchCaseInsensitiveNames(false),
		jsontext.AllowDuplicateNames(false),
		jsontext.AllowInvalidUTF8(false),
	)
}

// decodeStrict checks the whole payload's syntax before the typed decode,
// which stops at its first type mismatch, so a syntax error anywhere wins
// over a type error before it.
func decodeStrict(in []byte, out any) error {
	var raw jsontext.Value
	if err := unmarshalStrict(in, &raw); err != nil {
		return err
	}
	return unmarshalStrict(in, out)
}

// decodeReason maps a decoder error to rule 2, 3, 4 or 5's reason. prefix is
// the pointer of the value that was decoded, for a second-step decode.
func decodeReason(err error, prefix string) string {
	if se, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return fmt.Sprintf("duplicate field %s", quote(se.JSONPointer.LastToken()))
		}
		return fmt.Sprintf("not valid JSON at byte %d", se.ByteOffset)
	}
	if se, ok := errors.AsType[*json.SemanticError](err); ok {
		if errors.Is(err, json.ErrUnknownName) {
			return fmt.Sprintf("unknown field %s", quote(se.JSONPointer.LastToken()))
		}
		return fmt.Sprintf("field %s has the wrong type", quote(prefix+string(se.JSONPointer)))
	}
	return "not valid JSON at byte 0"
}

// present reports whether a raw member was sent and is not null.
func present(v jsontext.Value) bool {
	return len(v) > 0 && v.Kind() != 'n'
}

// sent is a window that passed rules 8 to 16, with its position as sent.
type sent struct {
	pos    int
	window Window
}

// failure is the first rule a window broke.
type failure struct {
	rule   int
	reason string
}

// validate applies rules 5 (power's shape) and 7 to 19 rule-major: for each
// group, the lowest-numbered failing rule wins, ties going to the lowest
// position. It then rounds, clamps from to now and sorts. ending holds the
// valid windows dropped for ending within MinWindow, rounded and clamped
// the same way, so the store can tell a re-send of a window in its last
// minute from a plan that leaves it out.
func validate(ws []wireWindow, now time.Time, l Limits) (out, ending []Window, r *Rejection) {
	now = now.UTC()
	for i, w := range ws {
		if present(w.Power) && w.Power.Kind() != '0' {
			return nil, nil, reject(now, "field %s has the wrong type", quote(fmt.Sprintf("/windows/%d/power", i)))
		}
	}
	if len(ws) > l.MaxWindows {
		return nil, nil, reject(now, "too many windows: %d, at most %d", len(ws), l.MaxWindows)
	}

	kept := make([]sent, 0, len(ws))
	var first *failure
	for i, w := range ws {
		win, f := checkWindow(i+1, w, now, l)
		if f != nil {
			if first == nil || f.rule < first.rule {
				first = f
			}
			continue
		}
		if win.Until.After(now.Add(l.MinWindow)) {
			kept = append(kept, sent{pos: i + 1, window: win})
		} else {
			ending = append(ending, win)
		}
	}
	if first != nil {
		return nil, nil, reject(now, "%s", first.reason)
	}

	for _, k := range kept {
		if k.window.Until.After(now.Add(l.Horizon)) {
			return nil, nil, reject(now, "window %d: until is more than %d h ahead", k.pos, int(l.Horizon/time.Hour))
		}
	}
	for _, k := range kept {
		if d := k.window.Until.Sub(k.window.From); d < l.MinWindow {
			return nil, nil, reject(now, "window %d: lasts %d s, at least %d s", k.pos, int(d/time.Second), int(l.MinWindow/time.Second))
		}
	}

	slices.SortStableFunc(kept, func(a, b sent) int { return a.window.From.Compare(b.window.From) })
	for i := 1; i < len(kept); i++ {
		a, b := kept[i-1], kept[i]
		if a.window.Until.After(b.window.From) {
			return nil, nil, reject(now, "windows %d and %d overlap", min(a.pos, b.pos), max(a.pos, b.pos))
		}
	}

	out = make([]Window, len(kept))
	for i, k := range kept {
		out[i] = k.window
	}
	return out, ending, nil
}

// checkWindow applies rules 8 to 16 to window n and returns it rounded, in
// UTC, with From clamped to now, or the first rule it broke.
func checkWindow(n int, w wireWindow, now time.Time, l Limits) (Window, *failure) {
	fail := func(rule int, format string, args ...any) (Window, *failure) {
		return Window{}, &failure{rule: rule, reason: fmt.Sprintf("window %d: ", n) + fmt.Sprintf(format, args...)}
	}
	if w.Mode == nil {
		return fail(8, `missing "mode"`)
	}
	mode := Mode(*w.Mode)
	if mode != Charge && mode != Discharge {
		return fail(9, "mode %s is not charge or discharge", quote(*w.Mode))
	}
	if !present(w.Power) {
		return fail(10, `missing "power"`)
	}
	limit := l.MaxChargeW
	if mode == Discharge {
		limit = l.MaxDischargeW
	}
	tok := string(w.Power)
	power, err := strconv.Atoi(tok)
	overflow := errors.Is(err, strconv.ErrRange)
	switch {
	case err != nil && !overflow:
		return fail(11, "power %s is not a whole number of watts", tok)
	case (overflow && tok[0] == '-') || power < 0:
		return fail(12, "power %s is negative; the mode gives the direction", tok)
	case overflow || power > limit:
		return fail(13, "%s power %s W is over the %d W limit", mode, tok, limit)
	}
	if w.Until == nil {
		return fail(14, `missing "until"`)
	}
	until, ok := parseTime(*w.Until)
	if !ok {
		return fail(15, "until %s is not an RFC 3339 time with an offset", quote(*w.Until))
	}
	from := now
	if w.From != nil {
		f, ok := parseTime(*w.From)
		if !ok {
			return fail(15, "from %s is not an RFC 3339 time with an offset", quote(*w.From))
		}
		if !f.Before(until) {
			return fail(16, "from is not before until")
		}
		from = maxTime(f, now)
	}
	if l.StepW > 0 {
		power -= power % l.StepW
	}
	return Window{Mode: mode, PowerW: power, From: from, Until: until}, nil
}

// parseTime parses an RFC 3339 time, which must carry an offset, into UTC
// truncated to the whole second, the precision the plan document keeps, so
// a recovered plan equals the command it came from.
func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC().Truncate(time.Second), true
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// reject builds a Rejection at now, its reason cut to 200 runes.
func reject(now time.Time, format string, args ...any) *Rejection {
	return &Rejection{At: now, Reason: cutRunes(fmt.Sprintf(format, args...), maxReason)}
}

// quote shows user text with %q, cut to 40 runes first so the result stays
// valid UTF-8.
func quote(s string) string {
	return strconv.Quote(cutRunes(s, maxQuoted))
}

// cutRunes returns at most the first n runes of s.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

package control

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const t13 = "2026-12-13T13:00:00Z"

var testNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func testLimits() Limits { return DefaultLimits(1000, 800) }

// win builds one window object. mode, from and until are JSON strings and
// power is a raw JSON token; an empty argument omits that member.
func win(mode, power, from, until string) string {
	var members []string
	if mode != "" {
		members = append(members, `"mode":`+strconv.Quote(mode))
	}
	if power != "" {
		members = append(members, `"power":`+power)
	}
	if from != "" {
		members = append(members, `"from":`+strconv.Quote(from))
	}
	if until != "" {
		members = append(members, `"until":`+strconv.Quote(until))
	}
	return "{" + strings.Join(members, ",") + "}"
}

// plan wraps window objects in a command.
func plan(windows ...string) string {
	return `{"windows":[` + strings.Join(windows, ",") + `]}`
}

func at(hour, minute, second int) time.Time {
	return time.Date(2026, 12, 13, hour, minute, second, 0, time.UTC)
}

func stamp(hour, minute, second int) string {
	return at(hour, minute, second).Format(time.RFC3339)
}

// reasonOf asserts err is a *Rejection stamped with testNow and returns its
// reason.
func reasonOf(t *testing.T, err error) string {
	t.Helper()
	r, ok := errors.AsType[*Rejection](err)
	if !ok {
		t.Fatalf("error = %v (%T), want *Rejection", err, err)
	}
	if !r.At.Equal(testNow) {
		t.Errorf("Rejection.At = %v, want %v", r.At, testNow)
	}
	if r.Error() != r.Reason {
		t.Errorf("Error() = %q, want the reason %q", r.Error(), r.Reason)
	}
	return r.Reason
}

func mustParse(t *testing.T, payload string) []Window {
	t.Helper()
	ws, err := ParseCommand([]byte(payload), testNow, testLimits())
	if err != nil {
		t.Fatalf("ParseCommand(%s) error = %v", payload, err)
	}
	return ws
}

func TestParseCommandRules(t *testing.T) {
	big := `{"windows":[]}`
	big += strings.Repeat(" ", 16385-len(big))

	var touching []string
	for i := range 49 {
		from := testNow.Add(time.Duration(i) * time.Hour).Format(time.RFC3339)
		until := testNow.Add(time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		touching = append(touching, win("charge", "200", from, until))
	}
	touching49 := plan(touching...)

	tests := []struct {
		name    string
		payload string
		reason  string
	}{
		{"1 too large", big, "plan larger than 16384 bytes"},
		{"3 top-level case", `{"Windows":[]}`, `unknown field "Windows"`},
		{"3 window member", `{"windows":[{"mode":"charge","power":200,"until":"` + t13 + `","extra":1}]}`, `unknown field "extra"`},
		{"4 top level", `{"windows":[],"windows":[]}`, `duplicate field "windows"`},
		{"4 window", `{"windows":[{"mode":"charge","mode":"charge","power":200,"until":"` + t13 + `"}]}`, `duplicate field "mode"`},
		{"5 windows object", `{"windows":{}}`, `field "/windows" has the wrong type`},
		{"5 mode number", `{"windows":[{"mode":1,"power":200,"until":"` + t13 + `"}]}`, `field "/windows/0/mode" has the wrong type`},
		{"6 absent", `{}`, `missing "windows"`},
		{"6 null", `{"windows":null}`, `missing "windows"`},
		{"7 too many", touching49, "too many windows: 49, at most 48"},
		{"8 no mode", plan(win("", "200", "", t13)), `window 1: missing "mode"`},
		{"9 bad mode", plan(win("idle", "200", "", t13)), `window 1: mode "idle" is not charge or discharge`},
		{"10 no power", plan(win("charge", "", "", t13)), `window 1: missing "power"`},
		{"11 fraction", plan(win("charge", "200.5", "", t13)), "window 1: power 200.5 is not a whole number of watts"},
		{"11 exponent", plan(win("charge", "2e2", "", t13)), "window 1: power 2e2 is not a whole number of watts"},
		{"12 negative", plan(win("charge", "-50", "", t13)), "window 1: power -50 is negative; the mode gives the direction"},
		{"13 charge cap", plan(win("charge", "1020", "", t13)), "window 1: charge power 1020 W is over the 1000 W limit"},
		{"13 discharge cap", plan(win("discharge", "801", "", t13)), "window 1: discharge power 801 W is over the 800 W limit"},
		{"14 no until", plan(win("charge", "200", "", "")), `window 1: missing "until"`},
		{"15 until", plan(win("charge", "200", "", "13:00")), `window 1: until "13:00" is not an RFC 3339 time with an offset`},
		{"15 from", plan(win("charge", "200", "2026-12-13T13:00:00", stamp(14, 0, 0))), `window 1: from "2026-12-13T13:00:00" is not an RFC 3339 time with an offset`},
		{"16 from after until", plan(win("charge", "200", stamp(14, 0, 0), t13)), "window 1: from is not before until"},
		{"17 horizon", plan(win("charge", "200", "", "2026-12-15T12:00:01Z")), "window 1: until is more than 48 h ahead"},
		{"18 too short", plan(win("charge", "200", stamp(12, 30, 0), stamp(12, 30, 59))), "window 1: lasts 59 s, at least 60 s"},
		{"19 overlap", plan(win("charge", "200", stamp(12, 30, 0), stamp(14, 0, 0)), win("charge", "200", stamp(12, 0, 0), t13)), "windows 1 and 2 overlap"},
		{"rule-major order", plan(win("charge", "1020", "", t13), win("idle", "200", "", t13)), `window 2: mode "idle" is not charge or discharge`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCommand([]byte(tc.payload), testNow, testLimits())
			if got := reasonOf(t, err); got != tc.reason {
				t.Errorf("reason = %q, want %q", got, tc.reason)
			}
		})
	}

	t.Run("2 trailing data", func(t *testing.T) {
		_, err := ParseCommand([]byte(`{"windows":[]}x`), testNow, testLimits())
		got := reasonOf(t, err)
		offset, ok := strings.CutPrefix(got, "not valid JSON at byte ")
		if !ok {
			t.Fatalf("reason = %q, want prefix %q", got, "not valid JSON at byte ")
		}
		if _, err := strconv.Atoi(offset); err != nil {
			t.Errorf("reason = %q, want an integer offset", got)
		}
	})
}

func TestParseCommandPowerShapes(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		reason  string
	}{
		{"string", plan(win("charge", `"200"`, "", t13)), `field "/windows/0/power" has the wrong type`},
		{"null", plan(win("charge", "null", "", t13)), `window 1: missing "power"`},
		{"overflow positive", plan(win("charge", "99999999999999999999", "", t13)), "window 1: charge power 99999999999999999999 W is over the 1000 W limit"},
		{"overflow negative", plan(win("charge", "-99999999999999999999", "", t13)), "window 1: power -99999999999999999999 is negative; the mode gives the direction"},
		{"type before missing mode", plan(win("", "200", "", t13), win("charge", `"200"`, "", t13)), `field "/windows/1/power" has the wrong type`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCommand([]byte(tc.payload), testNow, testLimits())
			if got := reasonOf(t, err); got != tc.reason {
				t.Errorf("reason = %q, want %q", got, tc.reason)
			}
		})
	}
}

func TestParseCommandRounding(t *testing.T) {
	for sent, want := range map[string]int{"175": 150, "40": 0, "1000": 1000, "999": 950} {
		ws := mustParse(t, plan(win("charge", sent, "", t13)))
		if len(ws) != 1 || ws[0].PowerW != want {
			t.Errorf("power %s: windows = %+v, want one window of %d W", sent, ws, want)
		}
	}
}

func TestParseCommandDropsEndedWindows(t *testing.T) {
	ws := mustParse(t, plan(
		win("charge", "200", stamp(10, 0, 0), stamp(11, 0, 0)),
		win("charge", "200", "", stamp(12, 0, 59)),
		win("discharge", "400", "", t13),
	))
	if len(ws) != 1 || ws[0].Mode != Discharge || !ws[0].Until.Equal(at(13, 0, 0)) {
		t.Fatalf("windows = %+v, want only the 13:00 discharge window", ws)
	}

	ws = mustParse(t, plan(win("charge", "200", "", stamp(11, 0, 0))))
	if ws == nil || len(ws) != 0 {
		t.Errorf("only ended windows: windows = %#v, want an empty non-nil slice", ws)
	}

	_, err := ParseCommand([]byte(plan(win("idle", "200", "", stamp(11, 0, 0)))), testNow, testLimits())
	if got, want := reasonOf(t, err), `window 1: mode "idle" is not charge or discharge`; got != want {
		t.Errorf("ended malformed window: reason = %q, want %q", got, want)
	}
}

func TestParseCommandTimes(t *testing.T) {
	ws := mustParse(t, plan(win("charge", "200", "", "2026-12-13T14:00:00+01:00")))
	if len(ws) != 1 || !ws[0].Until.Equal(at(13, 0, 0)) || ws[0].Until.Location() != time.UTC {
		t.Fatalf("offset until: windows = %+v, want until 13:00 UTC", ws)
	}
	if !ws[0].From.Equal(testNow) {
		t.Errorf("missing from: From = %v, want now", ws[0].From)
	}

	ws = mustParse(t, plan(win("charge", "200", stamp(11, 0, 0), t13)))
	if !ws[0].From.Equal(testNow) {
		t.Errorf("past from: From = %v, want now", ws[0].From)
	}

	_, err := ParseCommand([]byte(plan(win("charge", "200", "", "2026-12-13T13:00:00"))), testNow, testLimits())
	if got, want := reasonOf(t, err), `window 1: until "2026-12-13T13:00:00" is not an RFC 3339 time with an offset`; got != want {
		t.Errorf("until without offset: reason = %q, want %q", got, want)
	}

	ws = mustParse(t, plan(
		win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0)),
		win("charge", "300", t13, stamp(14, 0, 0)),
		win("charge", "200", "", t13),
	))
	if len(ws) != 3 {
		t.Fatalf("windows = %+v, want 3", ws)
	}
	for i, want := range []time.Time{testNow, at(13, 0, 0), at(15, 0, 0)} {
		if !ws[i].From.Equal(want) {
			t.Errorf("window %d From = %v, want %v (sorted by from)", i, ws[i].From, want)
		}
	}
}

func TestParseCommandTruncatesToSecond(t *testing.T) {
	ws := mustParse(t, plan(win("charge", "200", "2026-12-13T12:30:00.9Z", "2026-12-13T13:00:00.75Z")))
	if len(ws) != 1 || !ws[0].From.Equal(at(12, 30, 0)) || !ws[0].Until.Equal(at(13, 0, 0)) {
		t.Fatalf("fractional times: windows = %+v, want 12:30:00 to 13:00:00", ws)
	}

	s := NewStore(testLimits())
	mustCommand(t, s, plan(win("charge", "200", "", "2026-12-13T14:00:00.999999999+01:00")), testNow)
	if got := s.View(testNow).Plan.Windows[0].Until; !got.Equal(at(13, 0, 0)) {
		t.Errorf("accepted until = %v, want 13:00:00 UTC", got)
	}

	_, err := ParseCommand([]byte(plan(win("charge", "200", "2026-12-13T12:30:00.2Z", "2026-12-13T12:30:00.9Z"))), testNow, testLimits())
	if got, want := reasonOf(t, err), "window 1: from is not before until"; got != want {
		t.Errorf("from and until in the same second: reason = %q, want %q", got, want)
	}
}

func TestReasonTruncatesByRune(t *testing.T) {
	mode := strings.Repeat("é", 50)
	_, err := ParseCommand([]byte(plan(win(mode, "200", "", t13))), testNow, testLimits())
	got := reasonOf(t, err)
	want := fmt.Sprintf("window 1: mode %q is not charge or discharge", strings.Repeat("é", 40))
	if got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
	if !utf8.ValidString(got) {
		t.Errorf("reason %q is not valid UTF-8", got)
	}

	long := strings.Repeat("ü", 250)
	if cut := cutRunes(long, maxReason); utf8.RuneCountInString(cut) != 200 || !utf8.ValidString(cut) {
		t.Errorf("cutRunes(250 runes, 200) = %d runes, valid %v", utf8.RuneCountInString(cut), utf8.ValidString(cut))
	}
	if r := reject(testNow, "%s", long); utf8.RuneCountInString(r.Reason) != 200 {
		t.Errorf("reject reason = %d runes, want 200", utf8.RuneCountInString(r.Reason))
	}
}

func TestParseRecovered(t *testing.T) {
	recovered := `{
		"revision": 3,
		"accepted_at": "2026-12-13T11:00:00Z",
		"source": "command",
		"windows": [
			{"mode": "charge", "power": 200, "from": "2026-12-13T10:00:00Z", "until": "2026-12-13T11:30:00Z"},
			{"mode": "charge", "power": 200, "from": "2026-12-13T11:00:00Z", "until": "2026-12-13T13:00:00Z"},
			{"mode": "discharge", "power": 400, "from": "2026-12-13T15:00:00Z", "until": "2026-12-13T16:00:00Z"}
		],
		"active": {"mode": "charge", "power": 200, "from": "2026-12-13T11:00:00Z", "until": "2026-12-13T13:00:00Z"},
		"rejected": {"at": "2026-12-13T10:00:00Z", "reason": "windows 1 and 2 overlap"},
		"control": {"state": "holding", "since": "2026-12-13T11:00:05Z", "last_release_reason": null, "last_release_at": null}
	}`
	ws, err := ParseRecovered([]byte(recovered), testNow, testLimits())
	if err != nil {
		t.Fatalf("ParseRecovered error = %v", err)
	}
	want := []Window{
		{Mode: Charge, PowerW: 200, From: testNow, Until: at(13, 0, 0)},
		{Mode: Discharge, PowerW: 400, From: at(15, 0, 0), Until: at(16, 0, 0)},
	}
	if !sameWindows(ws, want) {
		t.Errorf("windows = %+v, want %+v", ws, want)
	}

	tests := []struct {
		name    string
		payload string
		limits  Limits
		reason  string
	}{
		{"unknown window member", `{"revision":1,"windows":[{"mode":"charge","power":200,"until":"` + t13 + `","extra":1}]}`, testLimits(), `unknown field "extra"`},
		{"duplicate windows", `{"windows":[],"windows":[]}`, testLimits(), `duplicate field "windows"`},
		{"wrong type", `{"windows":[{"mode":1,"power":200,"until":"` + t13 + `"}]}`, testLimits(), `field "/windows/0/mode" has the wrong type`},
		{"missing windows", `{"revision":1}`, testLimits(), `missing "windows"`},
		{"over the lowered cap", plan(win("charge", "800", "", t13)), DefaultLimits(500, 500), "window 1: charge power 800 W is over the 500 W limit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRecovered([]byte(tc.payload), testNow, tc.limits)
			if got := reasonOf(t, err); got != tc.reason {
				t.Errorf("reason = %q, want %q", got, tc.reason)
			}
		})
	}
}

// sameWindows compares mode, power, from and until, ignoring IDs.
func sameWindows(got, want []Window) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.Mode != w.Mode || g.PowerW != w.PowerW || !g.From.Equal(w.From) || !g.Until.Equal(w.Until) {
			return false
		}
	}
	return true
}

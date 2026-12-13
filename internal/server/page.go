package server

import (
	"embed"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// files holds the status page template.
//
//go:embed status.html.tmpl
var files embed.FS

// statusTmpl is the status page, parsed once at start-up so a broken
// template fails the process rather than a request.
var statusTmpl = template.Must(template.ParseFS(files, "status.html.tmpl"))

// dash is shown for a value that is absent.
const dash = "—"

// statusView is everything the status page shows, pre-formatted as strings
// so the template only ranges and branches.
type statusView struct {
	Mode    string
	Version string
	Uptime  string
	Now     string
	// Ready is "ready" or "not ready: <reason>", as /readyz reports it.
	Ready string
	// RefreshSeconds is the fast tier interval in whole seconds, at least 1,
	// or 0 for no refresh tag.
	RefreshSeconds int
	Link           []fieldView
	MQTT           []fieldView
	Control        []fieldView
	// ControlWindows are the queued plan windows, the active one excluded.
	ControlWindows []controlWindowView
	Tiers          []tierView
	// Minutes holds only the minutes past the hour with a non-zero count.
	Minutes      []minuteView
	MinutesTotal minuteView
	// LinkDown is the banner over the typed readings while the link is not
	// connected, or "".
	LinkDown string
	Typed    []groupView
	Raw      []rawView
	Oddities []oddityView
}

// fieldView is one labelled value.
type fieldView struct {
	Label, Value, Unit string
}

// controlWindowView is one row of the queued windows table.
type controlWindowView struct {
	Mode, Power, From, Until string
}

// groupView is one subsystem of the typed core.
type groupView struct {
	Name   string
	Fields []typedView
}

// typedView is one field of the typed core with the age and stale mark of
// the raw rows it is built from, formatted as the raw table formats them.
type typedView struct {
	Label, Value, Unit string
	// Age is how long ago its oldest source row was read, or "never read".
	Age string
	// Stale is "stale" when any source row is stale, or "".
	Stale string
}

// tierView is one row of the tier table.
type tierView struct {
	Tier, Interval, LastComplete, Age, LastDuration string
	Passes, Partial, Exceptions, Overruns           string
}

// minuteView is one minute past the hour, or the total over all of them.
type minuteView struct {
	Minute, Slow, Failures string
}

// rawView is one row of the raw table.
type rawView struct {
	Address, Name, Group, Tier, Value, Unit, Status string
	// Age is how long ago the block was read, or "never read".
	Age string
	// Stale is "stale" or "".
	Stale string
	Err   string
	// Masked is "masked" for a sensitive register, or "".
	Masked string
}

// oddityView is one recent oddity.
type oddityView struct {
	Register, Kind, Value, FirstSeen, LastSeen, Count string
}

// buildStatusView formats snap, as of now, for the status page, with the
// MQTT section from opts.MQTT and the Control section from opts.Control and
// snap.Control, each function called once.
func buildStatusView(snap *telemetry.Snapshot, opts Options, now time.Time) statusView {
	_, ready := snap.Readiness(now)
	v := statusView{
		Mode:           opts.Mode,
		Version:        orDash(opts.Version),
		Uptime:         now.Sub(opts.Started).Truncate(time.Second).String(),
		Now:            formatTime(now),
		Ready:          ready,
		RefreshSeconds: refreshSeconds(snap.Tier(stream.TierFast).Interval),
		Link:           linkFields(snap.Link, now),
		MQTT:           mqttFields(opts.MQTT, now),
		LinkDown:       linkDown(snap.Link, now),
		Typed:          typedGroups(snap, now),
	}
	v.Control, v.ControlWindows = controlView(opts.Control, snap.Control, now)
	for _, ts := range snap.Tiers {
		v.Tiers = append(v.Tiers, tierRow(ts, now))
	}
	v.Minutes, v.MinutesTotal = minuteRows(snap.Minutes)
	for _, r := range snap.Rows {
		v.Raw = append(v.Raw, rawRow(snap, r, now))
	}
	for _, o := range snap.Oddities {
		v.Oddities = append(v.Oddities, oddityView{
			Register:  o.Register,
			Kind:      string(o.Kind),
			Value:     o.Value,
			FirstSeen: formatTime(o.FirstSeen),
			LastSeen:  formatTime(o.LastSeen),
			Count:     strconv.Itoa(o.Count),
		})
	}
	return v
}

// refreshSeconds returns interval in whole seconds, at least 1, or 0 when
// interval is not positive.
func refreshSeconds(interval time.Duration) int {
	if interval <= 0 {
		return 0
	}
	return max(1, int(interval/time.Second))
}

// linkFields formats the link state and its counters.
func linkFields(l telemetry.Link, now time.Time) []fieldView {
	slowest := dash
	if l.Slowest.Duration > 0 {
		slowest = l.Slowest.Span.String() + " took " + l.Slowest.Duration.String() + " at " + formatTime(l.Slowest.At)
	}
	lastErr := dash
	if l.LastError != "" {
		lastErr = l.LastError
	}
	return []fieldView{
		{Label: "State", Value: l.State.String()},
		{Label: "Since", Value: formatTimeAge(l.Since, now)},
		{Label: "Next retry", Value: formatTime(l.NextRetry)},
		{Label: "Connections", Value: strconv.Itoa(l.Connections)},
		{Label: "Reconnects", Value: strconv.Itoa(l.Reconnects())},
		{Label: "Dial failures", Value: strconv.Itoa(l.DialFailures)},
		{Label: "Reads", Value: strconv.Itoa(l.Reads)},
		{Label: "Exceptions", Value: strconv.Itoa(l.Exceptions)},
		{Label: "Timeouts", Value: strconv.Itoa(l.Timeouts)},
		{Label: "Transport errors", Value: strconv.Itoa(l.TransportErrors)},
		{Label: "Slow reads", Value: strconv.Itoa(l.SlowReads)},
		{Label: "Slowest read", Value: slowest},
		{Label: "Last error", Value: lastErr},
		{Label: "Last error at", Value: formatTimeAge(l.LastErrorAt, now)},
	}
}

// mqttFields formats the MQTT status f returns, calling it once, with ages
// at now; a nil f shows MQTT as off.
func mqttFields(f func() MQTTStatus, now time.Time) []fieldView {
	st := MQTTStatus{State: "off"}
	if f != nil {
		st = f()
	}
	return []fieldView{
		{Label: "State", Value: st.State},
		{Label: "Device ID", Value: orDash(st.DeviceID)},
		{Label: "Last publish", Value: formatTimeAge(st.LastPublish, now)},
		{Label: "Publish failures", Value: strconv.Itoa(st.Failures)},
		{Label: "Last error", Value: orDash(st.LastError)},
		{Label: "Last error at", Value: formatTimeAge(st.LastErrorAt, now)},
	}
}

// controlView formats the Control section: its rows and the queued windows
// table, both from the one ControlStatus f returns (f is called once when
// not nil) and the poller's status c, with ages at now. A nil f or a c that
// is not enabled shows the state as off, every other row as a dash and no
// queued window.
func controlView(f func() ControlStatus, c telemetry.Control, now time.Time) ([]fieldView, []controlWindowView) {
	if f == nil {
		return controlRows("off"), nil
	}
	st := f()
	if !c.Enabled {
		return controlRows("off"), nil
	}
	return controlRows(
		controlState(c, now),
		controlPlan(st),
		activeWindow(st.Active),
		textAt(st.LastRejection, formatTime(st.LastRejectionAt)),
		textAt(string(c.LastReleaseReason), formatTimeAge(c.LastReleaseAt, now)),
		readBack(c, now),
		heartbeat(c, now),
		strconv.Itoa(c.Writes)+", "+strconv.Itoa(c.WriteFailures)+" failed, streak "+strconv.Itoa(c.Streak),
		textAt(c.LastError, formatTime(c.LastErrorAt)),
		"charge "+strconv.Itoa(st.MaxChargeW)+" W, discharge "+strconv.Itoa(st.MaxDischargeW)+" W",
	), queuedWindows(st)
}

// controlLabels are the Control section's row labels, in order.
var controlLabels = [...]string{"State", "Plan", "Active window", "Last rejection", "Last release",
	"Read-back", "Heartbeat", "Writes", "Last error", "Limits"}

// controlRows pairs values with controlLabels in order, showing a dash for
// every row past the last value.
func controlRows(values ...string) []fieldView {
	rows := make([]fieldView, len(controlLabels))
	for i, l := range controlLabels {
		rows[i] = fieldView{Label: l, Value: dash}
		if i < len(values) {
			rows[i].Value = values[i]
		}
	}
	return rows
}

// controlState formats the reconcile state, its reason when set and since
// when, with the age at now.
func controlState(c telemetry.Control, now time.Time) string {
	s := c.State
	if c.Reason != "" {
		s += ": " + c.Reason
	}
	if !c.Since.IsZero() {
		s += " since " + formatTimeAge(c.Since, now)
	}
	return s
}

// controlPlan formats the recovery state, then the plan's revision, source
// and acceptance time once a plan has been accepted.
func controlPlan(st ControlStatus) string {
	s := st.Recovery
	if s == "unavailable" {
		s += ": plan not subscribed"
	}
	if st.Revision != 0 {
		s += ", revision " + strconv.FormatUint(st.Revision, 10) + ", " + st.Source + ", accepted " + formatTime(st.AcceptedAt)
	}
	return s
}

// activeWindow formats w as "<mode> <power> W until <time>", or a dash for
// nil.
func activeWindow(w *ControlWindow) string {
	if w == nil {
		return dash
	}
	return w.Mode + " " + strconv.Itoa(w.PowerW) + " W until " + formatTime(w.Until)
}

// textAt formats text followed by " at " and at, or a dash when text is
// empty.
func textAt(text, at string) string {
	if text == "" {
		return dash
	}
	return text + " at " + at
}

// readBack formats the last control read with its age at now, or a dash
// when control has never been read.
func readBack(c telemetry.Control, now time.Time) string {
	if c.ReadAt.IsZero() {
		return dash
	}
	return "point " + strconv.FormatInt(c.PointRead, 10) + ", target " + strconv.FormatInt(c.TargetRead, 10) +
		" W, " + formatAge(now.Sub(c.ReadAt))
}

// heartbeat formats the last heartbeat's time and age at now and the count,
// or a dash before the first heartbeat.
func heartbeat(c telemetry.Control, now time.Time) string {
	if c.LastHeartbeat.IsZero() {
		return dash
	}
	return formatTimeAge(c.LastHeartbeat, now) + ", " + strconv.Itoa(c.Heartbeats)
}

// queuedWindows formats st's windows other than the active one, matched by
// its from and until rather than by the clock.
func queuedWindows(st ControlStatus) []controlWindowView {
	var rows []controlWindowView
	for _, w := range st.Windows {
		if st.Active != nil && w.From.Equal(st.Active.From) && w.Until.Equal(st.Active.Until) {
			continue
		}
		rows = append(rows, controlWindowView{
			Mode:  w.Mode,
			Power: strconv.Itoa(w.PowerW) + " W",
			From:  formatTime(w.From),
			Until: formatTime(w.Until),
		})
	}
	return rows
}

// tierRow formats one tier's pass history.
func tierRow(ts telemetry.TierStatus, now time.Time) tierView {
	interval, age, last := dash, dash, dash
	if ts.Interval > 0 {
		interval = ts.Interval.String()
	}
	if !ts.LastComplete.IsZero() {
		age = formatAge(now.Sub(ts.LastComplete))
	}
	if ts.LastDuration > 0 {
		last = ts.LastDuration.String()
	}
	return tierView{
		Tier:         ts.Tier.String(),
		Interval:     interval,
		LastComplete: formatTime(ts.LastComplete),
		Age:          age,
		LastDuration: last,
		Passes:       strconv.Itoa(ts.Passes),
		Partial:      strconv.Itoa(ts.Partial),
		Exceptions:   strconv.Itoa(ts.Exceptions),
		Overruns:     strconv.Itoa(ts.Overruns),
	}
}

// minuteRows returns the minutes with a non-zero count, in minute order,
// and the total over all sixty.
func minuteRows(m [60]telemetry.MinuteBucket) ([]minuteView, minuteView) {
	var rows []minuteView
	var slow, failures int
	for i, b := range m {
		slow += b.Slow
		failures += b.Failures
		if b.Slow == 0 && b.Failures == 0 {
			continue
		}
		rows = append(rows, minuteView{
			Minute:   ":" + twoDigits(i),
			Slow:     strconv.Itoa(b.Slow),
			Failures: strconv.Itoa(b.Failures),
		})
	}
	return rows, minuteView{Minute: "Total", Slow: strconv.Itoa(slow), Failures: strconv.Itoa(failures)}
}

// rawRow formats one row of the raw table.
func rawRow(snap *telemetry.Snapshot, r telemetry.Raw, now time.Time) rawView {
	v := rawView{
		Address: strconv.Itoa(int(r.Register.Address)),
		Name:    r.Register.Name,
		Group:   r.Register.Group.String(),
		Tier:    r.Tier.String(),
		Value:   dash,
		Unit:    r.Register.Unit,
		Status:  r.Register.Status.String(),
		Age:     "never read",
		Err:     r.Err,
	}
	if !r.ReadAt.IsZero() {
		v.Value = r.Value.String()
		v.Age = formatAge(now.Sub(r.ReadAt))
	}
	if snap.Stale(r, now) {
		v.Stale = "stale"
	}
	if r.Register.Sensitive {
		v.Masked = "masked"
	}
	return v
}

// linkDown returns the banner shown over the typed readings while the link
// is not connected, or "" while it is.
func linkDown(l telemetry.Link, now time.Time) string {
	if l.State == telemetry.LinkConnected {
		return ""
	}
	return "link down since " + formatTimeAge(l.Since, now) + "; values are last-good"
}

// typedGroups formats the typed core of snap by subsystem, with a dash for
// every nil field, and each field's age and stale mark at now.
func typedGroups(snap *telemetry.Snapshot, now time.Time) []groupView {
	r := &snap.Reading
	f := func(label, value, unit string, field any) typedView {
		return typedField(snap, label, value, unit, field, now)
	}
	return []groupView{
		{"Identity", []typedView{
			f("Manufacturer", str(r.Identity.Manufacturer), "", &r.Identity.Manufacturer),
			f("Firmware version", str(r.Identity.FirmwareVersion), "", &r.Identity.FirmwareVersion),
			f("Phase type", phaseType(r.Identity.PhaseType), "", &r.Identity.PhaseType),
		}},
		{"System", []typedView{
			f("Device time", deviceTime(r.System.DeviceTime), "", &r.System.DeviceTime),
			f("Device count", integer(r.System.DeviceCount), "", &r.System.DeviceCount),
			f("Master flag", integer(r.System.MasterFlag), "", &r.System.MasterFlag),
			f("Online devices", integer(r.System.OnlineDeviceCount), "", &r.System.OnlineDeviceCount),
			f("Online packs", integer(r.System.OnlinePackCount), "", &r.System.OnlinePackCount),
		}},
		{"Battery", []typedView{
			f("State of charge", integer(r.Battery.SOC), "%", &r.Battery.SOC),
			f("Power (+ charge / − discharge)", float(r.Battery.PowerW), "W", &r.Battery.PowerW),
			f("Full capacity", integer(r.Battery.FullCapacityWh), "Wh", &r.Battery.FullCapacityWh),
			f("Pack 1 state of charge", integer(r.Battery.Pack1SOC), "%", &r.Battery.Pack1SOC),
			f("Pack 1 state of health", integer(r.Battery.Pack1SOH), "%", &r.Battery.Pack1SOH),
			f("Cell temperature min", float(r.Battery.CellTempMinC), "°C", &r.Battery.CellTempMinC),
			f("Cell temperature max", float(r.Battery.CellTempMaxC), "°C", &r.Battery.CellTempMaxC),
			f("Cell voltage min", integer(r.Battery.CellVoltageMinMV), "mV", &r.Battery.CellVoltageMinMV),
			f("Cell voltage max", integer(r.Battery.CellVoltageMaxMV), "mV", &r.Battery.CellVoltageMaxMV),
		}},
		{"Grid", []typedView{
			f("Power (+ import / − export)", float(r.Grid.PowerW), "W", &r.Grid.PowerW),
			f("On grid", yesNo(r.Grid.OnGrid), "", &r.Grid.OnGrid),
		}},
		{"Inverter", []typedView{
			f("Active power (+ generation / − charge)", integer(r.Inverter.ActivePowerW), "W", &r.Inverter.ActivePowerW),
			f("Frequency", float(r.Inverter.FrequencyHz), "Hz", &r.Inverter.FrequencyHz),
		}},
		{"AC output", []typedView{
			f("Power", float(r.Home.ConsumptionW), "W", &r.Home.ConsumptionW),
		}},
		{"Energy", []typedView{
			f("Grid import", float(r.Energy.GridImportKWh), "kWh", &r.Energy.GridImportKWh),
			f("Grid export", float(r.Energy.GridExportKWh), "kWh", &r.Energy.GridExportKWh),
			f("Battery charge", float(r.Energy.BatteryChargeKWh), "kWh", &r.Energy.BatteryChargeKWh),
			f("Battery discharge", float(r.Energy.BatteryDischargeKWh), "kWh", &r.Energy.BatteryDischargeKWh),
			f("Solar", float(r.Energy.SolarKWh), "kWh", &r.Energy.SolarKWh),
			f("AC output", float(r.Energy.HomeConsumptionKWh), "kWh", &r.Energy.HomeConsumptionKWh),
		}},
		{"Faults", []typedView{
			f("System fault count", integer(r.Faults.SystemFaultCount), "", &r.Faults.SystemFaultCount),
			f("System fault codes", codes(r.Faults.SystemFaultCount, r.Faults.SystemFaultCodes), "", &r.Faults.SystemFaultCodes),
			f("Device error count", integer(r.Faults.DeviceErrorCount), "", &r.Faults.DeviceErrorCount),
			f("Device error codes", codes(r.Faults.DeviceErrorCount, r.Faults.DeviceErrorCodes), "", &r.Faults.DeviceErrorCodes),
		}},
		{"Settings", []typedView{
			f("Backup reserve", integer(r.Settings.BackupReservePct), "%", &r.Settings.BackupReservePct),
			f("SoC lower limit", integer(r.Settings.SOCLowerLimitPct), "%", &r.Settings.SOCLowerLimitPct),
			f("SoC upper limit", integer(r.Settings.SOCUpperLimitPct), "%", &r.Settings.SOCUpperLimitPct),
			f("Breaker capacity", integer(r.Settings.BreakerCapacityA), "A", &r.Settings.BreakerCapacityA),
			f("LED brightness", integer(r.Settings.LEDBrightnessPct), "%", &r.Settings.LEDBrightnessPct),
		}},
	}
}

// typedField formats one typed field, whose pointer into snap.Reading is
// field, with the age of its oldest-read source row ("never read" when none
// has been read) and "stale" when any source row is stale at now.
func typedField(snap *telemetry.Snapshot, label, value, unit string, field any, now time.Time) typedView {
	v := typedView{Label: label, Value: value, Unit: unit, Age: "never read"}
	var oldest time.Time
	for _, row := range snap.SourceRows(field) {
		if !row.ReadAt.IsZero() && (oldest.IsZero() || row.ReadAt.Before(oldest)) {
			oldest = row.ReadAt
		}
		if snap.Stale(row, now) {
			v.Stale = "stale"
		}
	}
	if !oldest.IsZero() {
		v.Age = formatAge(now.Sub(oldest))
	}
	return v
}

// str returns *p, or a dash for nil.
func str(p *string) string {
	if p == nil {
		return dash
	}
	return *p
}

// orDash returns s, or a dash when s is empty.
func orDash(s string) string {
	if s == "" {
		return dash
	}
	return s
}

// integer formats *p in decimal, or a dash for nil.
func integer(p *int64) string {
	if p == nil {
		return dash
	}
	return strconv.FormatInt(*p, 10)
}

// float formats *p as the shortest float32 form, as [stream.Value.String]
// does, or a dash for nil.
func float(p *float64) string {
	if p == nil {
		return dash
	}
	return strconv.FormatFloat(*p, 'f', -1, 32)
}

// yesNo returns "yes" or "no", or a dash for nil.
func yesNo(p *bool) string {
	switch {
	case p == nil:
		return dash
	case *p:
		return "yes"
	}
	return "no"
}

// phaseType names the phase type, falling back to the number for an
// undocumented value, or a dash for nil.
func phaseType(p *int64) string {
	if p == nil {
		return dash
	}
	switch *p {
	case 1:
		return "three-phase (1)"
	case 2:
		return "single-phase (2)"
	}
	return strconv.FormatInt(*p, 10)
}

// deviceTime formats the device clock, or a dash for nil.
func deviceTime(p *time.Time) string {
	if p == nil {
		return dash
	}
	return formatTime(*p)
}

// codes lists the non-zero codes, "none" when the count has been read and
// no code is non-zero, or a dash when the count has never been read.
func codes(count *int64, list []int64) string {
	if count == nil && len(list) == 0 {
		return dash
	}
	if len(list) == 0 {
		return "none"
	}
	s := make([]string, len(list))
	for i, c := range list {
		s[i] = strconv.FormatInt(c, 10)
	}
	return strings.Join(s, ", ")
}

// formatTime formats t in UTC to the second, or a dash for the zero time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return dash
	}
	return t.UTC().Format(time.DateTime) + " UTC"
}

// formatTimeAge formats t with its age at now, or a dash for the zero time.
func formatTimeAge(t time.Time, now time.Time) string {
	if t.IsZero() {
		return dash
	}
	return formatTime(t) + " (" + formatAge(now.Sub(t)) + ")"
}

// formatAge formats an age truncated to the second, such as "2s ago".
func formatAge(d time.Duration) string {
	return d.Truncate(time.Second).String() + " ago"
}

// twoDigits formats n, 0–59, with a leading zero.
func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

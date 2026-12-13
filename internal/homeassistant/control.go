// Control entities: the eight Home Assistant entities that show the daemon's
// device control, added to discovery only while control is on. The sensors
// read the plan state document at <base>/plan, which the caller builds and
// publishes; this package knows only its topic and its field names. The
// button sends the cancel command to <base>/plan/set.

package homeassistant

import "github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"

// Topics relative to "~" that the control entities read and press.
const (
	planStateTopic   = "~/plan"
	planCommandTopic = "~/plan/set"
)

// cancelPayload is the command that replaces the plan with no windows.
const cancelPayload = `{"windows":[]}`

// ControlEntities returns the control entity table, in publishing order:
// state, mode, signed power, until, the plan with its windows as attributes,
// the last rejection, the last release and the Cancel plan button. Every row
// is enabled and uses bridge availability only. Each call returns new
// slices.
func ControlEntities() []Entity {
	power := controlSensor("control_power", "Control power", "power", "",
		"{% if value_json.active %}{{ value_json.active.power if value_json.active.mode == 'charge' else -value_json.active.power }}{% else %}None{% endif %}")
	power.StateClass, power.Unit, power.Precision = "measurement", "W", 0

	plan := controlSensor("control_plan", "Control plan", "", "", "{{ value_json.windows | count }}")
	plan.JSONAttributesTemplate = "{{ {'windows': value_json.windows, 'revision': value_json.revision, 'accepted_at': value_json.accepted_at, 'source': value_json.source} | tojson }}"

	release := controlSensor("control_last_release", "Last release", "enum", "diagnostic",
		"{{ value_json.control.last_release_reason if value_json.control.last_release_reason else None }}",
		releaseReasons()...)
	release.JSONAttributesTemplate = "{{ {'at': value_json.control.last_release_at} | tojson }}"

	return []Entity{
		controlSensor("control_state", "Control state", "enum", "", "{{ value_json.control.state }}",
			telemetry.ControlOff, telemetry.ControlIdle, telemetry.ControlHolding, telemetry.ControlReleasing, telemetry.ControlFault),
		controlSensor("control_mode", "Control mode", "enum", "", "{{ value_json.active.mode if value_json.active else 'none' }}",
			"none", "charge", "discharge"),
		power,
		controlSensor("control_until", "Control until", "timestamp", "", "{{ value_json.active.until if value_json.active else None }}"),
		plan,
		controlSensor("control_last_rejection", "Control last rejection", "", "diagnostic",
			"{{ value_json.rejected.reason if value_json.rejected else None }}"),
		release,
		{
			Component: Button, Key: "control_cancel", Name: "Cancel plan",
			Precision: noPrecision, Enabled: on,
			CommandTopic: planCommandTopic, PayloadPress: cancelPayload, control: true,
		},
	}
}

// BuildControlRemoval returns the messages that remove the control entities
// while control is off: an empty payload on each control discovery topic, in
// table order, then an empty payload on [Config.PlanTopic] to clear the
// retained plan document.
func (c Config) BuildControlRemoval() []Message {
	es := ControlEntities()
	msgs := make([]Message, 0, len(es)+1)
	for _, e := range es {
		msgs = append(msgs, Message{Topic: c.DiscoveryTopic(e.Component, e.Key)})
	}
	return append(msgs, Message{Topic: c.PlanTopic()})
}

// controlSensor returns an enabled control sensor reading the plan document
// with template; options, when given, are its enum states.
func controlSensor(key, name, class, category, template string, options ...string) Entity {
	return Entity{
		Component: Sensor, Key: key, Name: name, DeviceClass: class, Category: category,
		Precision: noPrecision, Enabled: on, Options: options,
		StateTopic: planStateTopic, ValueTemplate: template, control: true,
	}
}

// releaseReasons returns [telemetry.ReleaseReasons] as strings.
func releaseReasons() []string {
	rs := telemetry.ReleaseReasons()
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	return out
}

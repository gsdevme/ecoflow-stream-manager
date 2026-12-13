package homeassistant

import (
	"encoding/json"
	"fmt"
)

// BuildDiscovery returns one discovery config per entity, in table order,
// then, when [Config.Control] is set, one per row of [ControlEntities], each
// on its [Config.DiscoveryTopic]; firmware fills the device block's
// sw_version and is left out when empty. Payload keys are in encoding/json's
// sorted map order, so two builds are byte-equal. The device ID is the only
// identifier in a topic, unique ID or device block; the serial number never
// reaches this package.
//
// Each config carries both object_id and default_entity_id, set to the same
// entity ID: current Home Assistant cores read default_entity_id and ignore
// object_id, older ones read only object_id, and unknown keys are dropped.
//
// A reading entity lists the bridge and device availability topics in full
// with availability_mode all, so it goes unavailable when either the bridge
// or the device does; the list entries spell out full topics rather than
// "~/…" so they do not rely on "~" expansion inside list items. A
// bridge-health entity uses only the bridge topic, so it can report a lost
// device, and so does a control entity, which describes the daemon.
//
// A table row reads its key from ~/state. A control sensor reads ~/plan with
// its own template, and the control button carries a command topic and no
// state keys.
func (c Config) BuildDiscovery(firmware string) ([]Message, error) {
	device := c.device(firmware)
	es := Entities()
	if c.Control {
		es = append(es, ControlEntities()...)
	}
	msgs := make([]Message, 0, len(es))
	for _, e := range es {
		payload, err := json.Marshal(c.discovery(e, device))
		if err != nil {
			return nil, fmt.Errorf("homeassistant: discovery %s: %w", e.Key, err)
		}
		msgs = append(msgs, Message{Topic: c.DiscoveryTopic(e.Component, e.Key), Payload: payload})
	}
	return msgs, nil
}

// device returns the device block every entity shares.
func (c Config) device(firmware string) map[string]any {
	d := map[string]any{
		"identifiers":  []string{c.DeviceID},
		"manufacturer": Manufacturer,
		"model":        Model,
		"name":         DeviceName,
	}
	if firmware != "" {
		d["sw_version"] = firmware
	}
	return d
}

// discovery returns the discovery config of e with the shared device block.
func (c Config) discovery(e Entity, device map[string]any) map[string]any {
	objectID := c.objectID(e.Key)
	p := map[string]any{
		"~":                 c.BaseTopic(),
		"name":              e.Name,
		"unique_id":         c.uniqueID(e.Key),
		"object_id":         objectID,
		"default_entity_id": e.Component + "." + objectID,
		"device":            device,
	}
	switch {
	case e.Component == Button:
		p["command_topic"] = e.CommandTopic
		p["payload_press"] = e.PayloadPress
		p["qos"] = 1
		p["retain"] = false
	case e.control:
		p["state_topic"] = e.StateTopic
		p["value_template"] = e.ValueTemplate
	case e.Component == BinarySensor:
		p["state_topic"] = "~/state"
		p["value_template"] = "{% if value_json." + e.Key + " is none %}None{% elif value_json." + e.Key + " %}ON{% else %}OFF{% endif %}"
		p["payload_on"] = "ON"
		p["payload_off"] = "OFF"
	default:
		p["state_topic"] = "~/state"
		p["value_template"] = "{{ value_json." + e.Key + " }}"
	}
	if e.Options != nil {
		p["options"] = e.Options
	}
	if e.JSONAttributesTemplate != "" {
		p["json_attributes_topic"] = planStateTopic
		p["json_attributes_template"] = e.JSONAttributesTemplate
	}
	if e.Bridge() {
		p["availability_topic"] = "~/availability"
		p["payload_available"] = Online
		p["payload_not_available"] = Offline
	} else {
		p["availability"] = []map[string]string{
			availabilityEntry(c.AvailabilityTopic()),
			availabilityEntry(c.DeviceAvailabilityTopic()),
		}
		p["availability_mode"] = "all"
	}
	for key, v := range map[string]string{
		"device_class":        e.DeviceClass,
		"state_class":         e.StateClass,
		"unit_of_measurement": e.Unit,
		"entity_category":     e.Category,
	} {
		if v != "" {
			p[key] = v
		}
	}
	if e.Precision >= 0 {
		p["suggested_display_precision"] = e.Precision
	}
	if !e.Enabled {
		p["enabled_by_default"] = false
	}
	return p
}

// availabilityEntry returns one entry of an availability list, with Home
// Assistant's default payloads spelled out.
func availabilityEntry(topic string) map[string]string {
	return map[string]string{
		"topic":                 topic,
		"payload_available":     Online,
		"payload_not_available": Offline,
	}
}

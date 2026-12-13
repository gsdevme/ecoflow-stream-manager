package homeassistant

// Component values of an entity: the Home Assistant MQTT platforms used.
const (
	Sensor       = "sensor"
	BinarySensor = "binary_sensor"
	Button       = "button"
)

// Device block constants, default prefixes and availability payloads.
const (
	Manufacturer           = "EcoFlow"
	Model                  = "STREAM AC 5000"
	DeviceName             = "EcoFlow STREAM"
	DefaultTopicPrefix     = "ecoflow-stream"
	DefaultDiscoveryPrefix = "homeassistant"
	DefaultObjectIDPrefix  = "ecoflow_stream"
	Online                 = "online"
	Offline                = "offline"
)

// Config names one device's topics and identity: the discovery prefix
// (HA_DISCOVERY_PREFIX), the topic prefix (MQTT_TOPIC_PREFIX), the device
// ID and the entity ID prefix (HA_OBJECT_ID_PREFIX).
type Config struct {
	DiscoveryPrefix string
	TopicPrefix     string
	DeviceID        string
	ObjectIDPrefix  string
	// Control adds the configs of [ControlEntities] to [Config.BuildDiscovery].
	Control bool
}

// Message is one publish; the publisher applies QoS 1 and retain.
type Message struct {
	Topic   string
	Payload []byte
}

// BaseTopic returns <TopicPrefix>/<DeviceID>, the "~" of every discovery
// config; nothing is published to it.
func (c Config) BaseTopic() string {
	return c.TopicPrefix + "/" + c.DeviceID
}

// StateTopic returns the topic of the state document, <base>/state.
func (c Config) StateTopic() string {
	return c.BaseTopic() + "/state"
}

// AvailabilityTopic returns the bridge availability topic,
// <base>/availability, which also carries the Last Will.
func (c Config) AvailabilityTopic() string {
	return c.BaseTopic() + "/availability"
}

// DeviceAvailabilityTopic returns the device availability topic,
// <base>/device.
func (c Config) DeviceAvailabilityTopic() string {
	return c.BaseTopic() + "/device"
}

// PlanTopic returns the topic of the plan state document, <base>/plan, which
// the control entities read.
func (c Config) PlanTopic() string {
	return c.BaseTopic() + "/plan"
}

// PlanCommandTopic returns the topic Home Assistant sends plans to,
// <base>/plan/set, which the control button presses.
func (c Config) PlanCommandTopic() string {
	return c.BaseTopic() + "/plan/set"
}

// DiscoveryTopic returns the discovery config topic of the entity key of
// component: <DiscoveryPrefix>/<component>/<DeviceID>_<key>/config.
func (c Config) DiscoveryTopic(component, key string) string {
	return c.DiscoveryPrefix + "/" + component + "/" + c.uniqueID(key) + "/config"
}

// uniqueID returns the unique ID of the entity key, <DeviceID>_<key>.
func (c Config) uniqueID(key string) string {
	return c.DeviceID + "_" + key
}

// objectID returns the entity ID suffix of the entity key,
// <ObjectIDPrefix>_<key>.
func (c Config) objectID(key string) string {
	return c.ObjectIDPrefix + "_" + key
}

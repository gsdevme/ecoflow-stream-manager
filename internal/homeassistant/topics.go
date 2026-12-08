package homeassistant

// Component values of an entity: the Home Assistant MQTT platforms used.
const (
	Sensor       = "sensor"
	BinarySensor = "binary_sensor"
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

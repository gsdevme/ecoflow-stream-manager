// Package mqtt is the broker client: an autopaho connection manager with a
// retained "offline" Last Will, a gated reconnect hook and QoS 1 publish.
// Its errors never name the broker's address.
//
// The client is publish-only: it subscribes to nothing and sets no inbound
// message handler. It knows nothing of Home Assistant; the topics and
// payloads it carries are built by its callers, and the only topic it names
// itself is the Will topic it is given.
//
// The connection manager outlives the context passed to Connect. Cancelling
// the manager's context makes autopaho send a normal DISCONNECT, which tells
// the broker to discard the Will; if serve's context ended the manager, a
// signal would disconnect cleanly before teardown could publish "offline"
// and leave the retained availability topics "online". Only Disconnect
// ends the manager.
package mqtt

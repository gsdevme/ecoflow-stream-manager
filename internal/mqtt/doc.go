// Package mqtt is the broker client: an autopaho connection manager with a
// retained "offline" Last Will, a gated reconnect hook, QoS 1 publish and,
// when given subscriptions, a subscribe step on every connection and inbound
// delivery by exact topic. Its errors never name the broker's address.
//
// With no subscriptions the client subscribes to nothing and sets no inbound
// message handler. With them, each connection subscribes in one SUBSCRIBE
// before its connection-up hook and reports Connected only once that step
// has finished, so nothing gated on Connected, such as bridge online, is
// published before the subscriptions exist. It knows nothing of Home
// Assistant or the plan; the topics, payloads and handlers it carries come
// from its callers, the only topic it names itself is the Will topic it is
// given, and it imports no internal package.
//
// The connection manager outlives the context passed to Connect. Cancelling
// the manager's context makes autopaho send a normal DISCONNECT, which tells
// the broker to discard the Will; if serve's context ended the manager, a
// signal would disconnect cleanly before teardown could publish "offline"
// and leave the retained availability topics "online". Only Disconnect
// ends the manager.
package mqtt

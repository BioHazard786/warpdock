// Package proto holds the frames of the hub ↔ agent WebSocket (protocol/PROTOCOL.md §3).
package proto

import (
	"encoding/json"
	"time"
)

const (
	PingEvery   = 20 * time.Second
	ReadTimeout = 60 * time.Second // either side drops a connection silent for this long
	MaxFrame    = 8 << 20
)

type Frame struct {
	Type   string          `json:"type"` // hello, call, reply, stream, ping, event, ack
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Hello  *Hello          `json:"hello,omitempty"`
	Event  *Event          `json:"event,omitempty"`
}

// Event is something on a host people should hear about. The agent sends it as an "event" frame
// until the hub answers "ack" with its ID, across reconnects.
type Event struct {
	ID        string    `json:"id"` // unique per agent: the hub stores each once
	Kind      string    `json:"kind"`
	Stack     string    `json:"stack,omitempty"`
	Container string    `json:"container,omitempty"`
	Deploy    string    `json:"deploy,omitempty"`
	Text      string    `json:"text"` // one sentence for people
	At        time.Time `json:"at"`
}

// Protocol is the major version of this file's contract (protocol/PROTOCOL.md, "Compatibility").
// An agent from before it sends none, which reads as 0.
const Protocol = 1

type Hello struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol,omitempty"`
	Hostname string `json:"hostname"`
	Docker   string `json:"docker"`
	ReadOnly bool   `json:"readOnly"`
	Self     string `json:"self,omitempty"` // the stack the agent runs in
}

// Version is set at build time: -ldflags "-X github.com/BioHazard786/warpdock/engine/internal/proto.Version=v1.2.3".
var Version = "dev"

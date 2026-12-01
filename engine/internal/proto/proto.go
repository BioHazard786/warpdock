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
	Type   string          `json:"type"` // hello, call, reply, stream, ping
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Hello  *Hello          `json:"hello,omitempty"`
}

type Hello struct {
	Version  string `json:"version"`
	Hostname string `json:"hostname"`
	Docker   string `json:"docker"`
	ReadOnly bool   `json:"readOnly"`
	Self     string `json:"self,omitempty"` // the stack the agent runs in
}

// Version is set at build time: -ldflags "-X github.com/BioHazard786/warpdock/engine/internal/proto.Version=v1.2.3".
var Version = "dev"

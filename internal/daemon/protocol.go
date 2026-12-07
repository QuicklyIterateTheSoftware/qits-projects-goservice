// Package daemon is this service's end of the desk daemon's wire (the Java
// agenthost package): the control socket a project's desk daemon dials
// (/projects/daemon/{projectId}), the registry of the connected daemons, the
// reverse tunnel that carries every call into a daemon
// (/projects/daemon/stream/<nonce>), the proxy that reaches a daemon from
// outside (/projects/container/{projectId}/…), and a client of the daemon's
// own API.
//
// The wire is inbound: a daemon dials this service, and only a daemon that
// dialled is reached. Nothing here starts, stops or leases a container.
package daemon

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// The daemon's protocol (qits-projects-daemon DaemonProtocol): its frames
// are JSON text messages with a "type".
const (
	TypeHello              = "hello"
	TypeHeartbeat          = "heartbeat"
	TypeClientLog          = "clientLog"
	TypeCommandChunk       = "commandChunk"
	TypeCommandExit        = "commandExit"
	TypeProjectInfo        = "projectInfo"
	TypeProvisioned        = "provisioned"
	TypeProvisionFailed    = "provisionFailed"
	TypeAgentActivity      = "agentActivity"
	TypeProjectChanged     = "projectChanged"
	TypeSessionReport      = "sessionReport"
	TypeAck                = "ack"
	TypeRunCommand         = "runCommand"
	TypeDescribe           = "describe"
	TypeOpenStream         = "openStream"
	TypeSessionCredentials = "sessionCredentials"
	TypeSessions           = "sessions"
)

// The capability versions a daemon announces in its hello.
const (
	// TunnelCapability serves OpenStream: the reverse tunnel.
	TunnelCapability = 1
	// SessionCredentialsCapability takes the sessionCredentials frame.
	SessionCredentialsCapability = 2
	// SessionsCapability takes the sessions frame and reports sessions.
	SessionsCapability = 3
	// NamedAgentsCapability hosts the named agents.
	NamedAgentsCapability = 4
)

// Agent activity states.
const (
	ActivityIdle    = "IDLE"
	ActivityBusy    = "BUSY"
	ActivityWaiting = "WAITING"
	ActivityEnded   = "ENDED"
)

// A session's desired state, as the sessions frame asks for it.
const (
	Running = "RUNNING"
	Stopped = "STOPPED"
)

// The keys of the desk's own sessions and credentials.
const (
	FrontDeskKey  = "front-desk"
	DeskAgentsKey = "desk-agents"
	// NamedAgentKeyPrefix goes before a named agent's name in a session
	// key: agent:ui-builder.
	NamedAgentKeyPrefix = "agent:"
)

// agentName is a named agent's name (Java NamedAgents.NAME).
var agentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidName reports whether name is a named agent's name.
func ValidName(name string) bool { return agentName.MatchString(name) }

// AgentKey is a named agent's session key.
func AgentKey(name string) string { return NamedAgentKeyPrefix + name }

// AgentName is the named agent a session key names; false for none.
func AgentName(key string) (string, bool) {
	name, ok := strings.CutPrefix(key, NamedAgentKeyPrefix)
	if !ok || !ValidName(name) {
		return "", false
	}
	return name, true
}

// Frame is any frame a daemon sends, with every field the service reads.
type Frame struct {
	Type              string          `json:"type"`
	ProjectID         string          `json:"projectId"`
	RepoName          string          `json:"repoName"`
	CapabilityVersion int             `json:"capabilityVersion"`
	DaemonVersion     string          `json:"daemonVersion"`
	DaemonBuildTime   string          `json:"daemonBuildTime"`
	Level             string          `json:"level"`
	Message           string          `json:"message"`
	Head              string          `json:"head"`
	CommandID         string          `json:"commandId"`
	SessionID         string          `json:"sessionId"`
	State             string          `json:"state"`
	At                int64           `json:"at"`
	Topic             string          `json:"topic"`
	Sessions          []ReportedState `json:"sessions"`
}

// ReportedState is one session of a sessionReport.
type ReportedState struct {
	Key       string `json:"key"`
	State     string `json:"state"`
	CommandID string `json:"commandId"`
	SessionID string `json:"sessionId"`
	Detail    string `json:"detail"`
}

// Find is the report's session of key.
func Find(sessions []ReportedState, key string) (ReportedState, bool) {
	for _, s := range sessions {
		if s.Key == key {
			return s, true
		}
	}
	return ReportedState{}, false
}

var errNoType = errors.New("daemon: a frame without a type")

// Decode reads one frame. A frame of a type this service does not know
// decodes too: the registry ignores it.
func Decode(raw []byte) (Frame, error) {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return Frame{}, err
	}
	if f.Type == "" {
		return Frame{}, errNoType
	}
	return f, nil
}

// Ack answers a hello.
type Ack struct {
	Type string `json:"type"`
}

// OpenStream asks the daemon to dial back for one stream.
type OpenStream struct {
	Type  string `json:"type"`
	Nonce string `json:"nonce"`
	Path  string `json:"path"`
}

// Credential is one session's token. Token is a credential: never log it.
type Credential struct {
	Key     string `json:"key"`
	Token   string `json:"token"`
	Subject string `json:"subject"`
}

// String names the key and subject only.
func (c Credential) String() string {
	return "Credential[key=" + c.Key + ", subject=" + c.Subject + ", token=<redacted>]"
}

// GoString names the key and subject only.
func (c Credential) GoString() string { return c.String() }

// SessionCredentials is the tokens the daemon's sessions run on.
type SessionCredentials struct {
	Type        string       `json:"type"`
	Credentials []Credential `json:"credentials"`
}

// Entity is what a refinement session is told of its work item.
type Entity struct {
	QualifiedID *string `json:"qualifiedId"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	Blocked     bool    `json:"blocked"`
	BlockSource *string `json:"blockSource"`
}

// Session is one session the daemon is asked to keep.
type Session struct {
	Key             string  `json:"key"`
	Surface         string  `json:"surface"`
	State           string  `json:"state"`
	ResumeSessionID *string `json:"resumeSessionId"`
	Entity          *Entity `json:"entity"`
}

// Sessions is every session the daemon is asked to keep.
type Sessions struct {
	Type     string    `json:"type"`
	Sessions []Session `json:"sessions"`
}

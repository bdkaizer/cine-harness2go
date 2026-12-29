// Package atif implements the subset of the Agent Trajectory Interchange
// Format v2.0 (Harbor RFC 0004, `ATIF-v2.0`, status Draft; pinned copy under
// `spec/atif/`) that charness2go uses as its internal trajectory model.
//
// Supported:
//   - "events" documents (`.atif-e.jsonl`): an append-only NDJSON journal
//     written by [Journal] and read by [ReadDocument] with the spec's
//     crash-tolerant reader rules (a torn final line is ignored).
//   - Linear consolidation ([Consolidate]) of events into a "trajectories"
//     document (`.atif.jsonl`) following the RFC's Phase 2 turn state machine
//     and Phase 3 derived fields.
//
// Not supported (rejected or dropped): branch/rewind events
// ([ErrBranchUnsupported]), Delta Mode, context compaction, blob offloading,
// `.atif.tar.zst` archives, and Proto/SQL projections. Fields outside the
// modelled subset are dropped on decode; charness2go is the only producer and
// consumer of these journals, so this is a deliberate, documented loss.
//
// All optional fields follow the RFC's omitted-as-unknown rule: pointer and
// omitempty fields are left unset rather than written as zero values.
package atif

import "encoding/json"

// SchemaVersion is the only accepted `schema_version`.
const SchemaVersion = "ATIF-v2.0"

// Document types.
const (
	DocEvents       = "events"
	DocTrajectories = "trajectories"
)

// Record types (`AtifRecord.type`).
const (
	TypeMeta       = "meta"
	TypeEvent      = "event"
	TypeSession    = "session"
	TypeTrajectory = "trajectory"
	TypeStep       = "step"
	TypeExtension  = "extension"
)

// Extensions maps a reverse-DNS or URI namespace to a raw JSON object.
// Merging replaces whole namespaces (no recursive merge).
type Extensions map[string]json.RawMessage

// Record is one NDJSON line. Exactly one payload pointer matching Type is set.
type Record struct {
	Type         string            `json:"type"`
	SessionID    string            `json:"session_id,omitempty"`
	TrajectoryID string            `json:"trajectory_id,omitempty"`
	Meta         *DocumentMeta     `json:"meta,omitempty"`
	Event        *Event            `json:"event,omitempty"`
	Session      *Session          `json:"session,omitempty"`
	Trajectory   *Trajectory       `json:"trajectory,omitempty"`
	Step         *Step             `json:"step,omitempty"`
	Extension    *ExtensionPayload `json:"extension,omitempty"`
}

// DocumentMeta is the line-1 header of every document.
type DocumentMeta struct {
	SchemaVersion string     `json:"schema_version"`
	DocumentType  string     `json:"document_type"`
	CreateTime    string     `json:"create_time,omitempty"`
	Extensions    Extensions `json:"extensions,omitempty"`
}

// ExtensionPayload is a namespaced extension row or canonical extension action.
type ExtensionPayload struct {
	Namespace string          `json:"namespace"`
	Data      json.RawMessage `json:"data"`
}

// Principal identifies a caller or actor.
type Principal struct {
	Identifier string     `json:"identifier,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

// ErrorInfo is a structured error.
type ErrorInfo struct {
	Code       string     `json:"code,omitempty"`
	Message    string     `json:"message,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

// Session carries optional multi-trajectory run metadata.
type Session struct {
	Title      string     `json:"title,omitempty"`
	Principal  *Principal `json:"principal,omitempty"`
	StartTime  string     `json:"start_time,omitempty"`
	EndTime    string     `json:"end_time,omitempty"`
	Tags       []string   `json:"tags,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

// Trajectory is both the consolidated trajectory row and, in events
// documents, the `TrajectoryPatch` payload (derived fields unset).
type Trajectory struct {
	ParentTrajectoryID    string   `json:"parent_trajectory_id,omitempty"`
	ParentReason          string   `json:"parent_reason,omitempty"`
	ParentEventID         string   `json:"parent_event_id,omitempty"`
	ParentActionID        string   `json:"parent_action_id,omitempty"`
	ParentStepID          *int     `json:"parent_step_id,omitempty"`
	AncestorTrajectoryIDs []string `json:"ancestor_trajectory_ids,omitempty"`
	ChildTrajectoryIDs    []string `json:"child_trajectory_ids,omitempty"`
	TrajectoryDepth       *int     `json:"trajectory_depth,omitempty"`

	Version   string     `json:"version,omitempty"`
	Title     string     `json:"title,omitempty"`
	Principal *Principal `json:"principal,omitempty"`
	Status    string     `json:"status,omitempty"`
	Error     *ErrorInfo `json:"error,omitempty"`
	StartTime string     `json:"start_time,omitempty"`
	EndTime   string     `json:"end_time,omitempty"`

	Agent        *AgentMetadata `json:"agent,omitempty"`
	Environments []Environment  `json:"environments,omitempty"`
	StepCount    *int           `json:"step_count,omitempty"`
	FirstStepID  *int           `json:"first_step_id,omitempty"`
	FinalMetrics *FinalMetrics  `json:"final_metrics,omitempty"`

	Tags       []string   `json:"tags,omitempty"`
	Notes      string     `json:"notes,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

// AgentMetadata describes the agent harness.
type AgentMetadata struct {
	Name               string           `json:"name,omitempty"`
	Version            string           `json:"version,omitempty"`
	Role               string           `json:"role,omitempty"`
	Identifier         string           `json:"identifier,omitempty"`
	Model              *ModelMetadata   `json:"model,omitempty"`
	SystemInstructions string           `json:"system_instructions,omitempty"`
	Tools              []ToolDefinition `json:"tools,omitempty"`
	Extensions         Extensions       `json:"extensions,omitempty"`
}

// ModelMetadata describes an LLM.
type ModelMetadata struct {
	Name            string          `json:"name,omitempty"`
	Provider        string          `json:"provider,omitempty"`
	Version         string          `json:"version,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	Parameters      json.RawMessage `json:"parameters,omitempty"`
	Extensions      Extensions      `json:"extensions,omitempty"`
}

// ToolDefinition is an MCP-aligned tool schema.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	MCPServer   string          `json:"mcp_server,omitempty"`
	Extensions  Extensions      `json:"extensions,omitempty"`
}

// Environment is an `EnvironmentDefinition`.
type Environment struct {
	Name       string     `json:"name,omitempty"`
	OS         string     `json:"os,omitempty"`
	Arch       string     `json:"arch,omitempty"`
	Cwd        string     `json:"cwd,omitempty"`
	Shell      string     `json:"shell,omitempty"`
	VCS        *VCSInfo   `json:"vcs,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

// VCSInfo describes the working-tree revision.
type VCSInfo struct {
	System  string `json:"system,omitempty"`
	RepoURI string `json:"repo_uri,omitempty"`
	RootDir string `json:"root_dir,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Dirty   *bool  `json:"dirty,omitempty"`
}

// Event is a `TrajectoryEvent`: exactly one of Session, Trajectory, Step, or
// Action is set (Branch is parsed only so it can be rejected).
type Event struct {
	EventID    string          `json:"event_id"`
	Branch     json.RawMessage `json:"branch,omitempty"`
	Seq        *int64          `json:"seq,omitempty"`
	Timestamp  string          `json:"timestamp"`
	ResponseID string          `json:"response_id,omitempty"`
	Session    *Session        `json:"session,omitempty"`
	Trajectory *Trajectory     `json:"trajectory,omitempty"`
	Step       *Step           `json:"step,omitempty"`
	Action     *Action         `json:"action,omitempty"`
	Extensions Extensions      `json:"extensions,omitempty"`
}

// Step sources.
const (
	SourceSystem = "system"
	SourceUser   = "user"
	SourceAgent  = "agent"
)

// Step is one interaction turn.
type Step struct {
	StepID     *int           `json:"step_id,omitempty"`
	EventIDs   []string       `json:"event_ids,omitempty"`
	Source     string         `json:"source"`
	AgentName  string         `json:"agent_name,omitempty"`
	StartTime  string         `json:"start_time,omitempty"`
	EndTime    string         `json:"end_time,omitempty"`
	Model      *ModelMetadata `json:"model,omitempty"`
	Content    []ContentPart  `json:"content,omitempty"`
	Actions    []*Action      `json:"actions,omitempty"`
	Error      *ErrorInfo     `json:"error,omitempty"`
	StopReason string         `json:"stop_reason,omitempty"`
	Metrics    *StepMetrics   `json:"metrics,omitempty"`
	Extensions Extensions     `json:"extensions,omitempty"`
}

// ContentPart is one interleaved content block; exactly one payload is set.
type ContentPart struct {
	Type       string            `json:"type,omitempty"`
	Text       *string           `json:"text,omitempty"`
	Reasoning  *ReasoningContent `json:"reasoning,omitempty"`
	Data       json.RawMessage   `json:"data,omitempty"`
	ActionID   string            `json:"action_id,omitempty"`
	Extensions Extensions        `json:"extensions,omitempty"`
}

// ReasoningContent is model reasoning (verbatim or summarised).
type ReasoningContent struct {
	Text       *string `json:"text,omitempty"`
	Summarized *bool   `json:"summarized,omitempty"`
	Signature  string  `json:"signature,omitempty"`
}

// Action is a tool call, its output, timing, and error.
type Action struct {
	ActionID       string           `json:"action_id"`
	EventIDs       []string         `json:"event_ids,omitempty"`
	Type           string           `json:"type,omitempty"`
	ParentActionID string           `json:"parent_action_id,omitempty"`
	TaskID         string           `json:"task_id,omitempty"`
	Errored        *bool            `json:"errored,omitempty"`
	Error          *ErrorInfo       `json:"error,omitempty"`
	Name           string           `json:"name,omitempty"`
	Arguments      json.RawMessage  `json:"arguments,omitempty"`
	Output         []ContentPart    `json:"output,omitempty"`
	StartTime      string           `json:"start_time,omitempty"`
	EndTime        string           `json:"end_time,omitempty"`
	Canonical      *CanonicalAction `json:"canonical,omitempty"`
	Metrics        *StepMetrics     `json:"metrics,omitempty"`
	Extensions     Extensions       `json:"extensions,omitempty"`
}

// CanonicalAction is the harness-agnostic overlay; at most one variant is set.
type CanonicalAction struct {
	Type         string                 `json:"type,omitempty"`
	Reason       string                 `json:"reason,omitempty"`
	ShellCommand *CanonicalShellCommand `json:"shell_command,omitempty"`
	Subagent     *CanonicalSubagent     `json:"subagent,omitempty"`
	MessageSend  *CanonicalMessageSend  `json:"message_send,omitempty"`
	MessageRead  *CanonicalMessageRead  `json:"message_read,omitempty"`
	Extension    *ExtensionPayload      `json:"extension,omitempty"`
}

// CanonicalShellCommand is a shell execution.
type CanonicalShellCommand struct {
	TaskID     string `json:"task_id,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	Command    string `json:"command,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	TimeoutSec *int   `json:"timeout_sec,omitempty"`
}

// CanonicalSubagent is a delegated subagent invocation.
type CanonicalSubagent struct {
	TrajectoryID string `json:"trajectory_id,omitempty"`
	URI          string `json:"uri,omitempty"`
	AgentName    string `json:"agent_name,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
}

// MessageParticipant identifies a message sender or recipient.
type MessageParticipant struct {
	Name         string `json:"name,omitempty"`
	TrajectoryID string `json:"trajectory_id,omitempty"`
	Identifier   string `json:"identifier,omitempty"`
}

// CanonicalMessageSend is an inter-agent message post.
type CanonicalMessageSend struct {
	Sender     *MessageParticipant  `json:"sender,omitempty"`
	Recipients []MessageParticipant `json:"recipients,omitempty"`
	Broadcast  *bool                `json:"broadcast,omitempty"`
	TaskID     string               `json:"task_id,omitempty"`
	ChannelID  string               `json:"channel_id,omitempty"`
	ThreadID   string               `json:"thread_id,omitempty"`
	MessageID  string               `json:"message_id,omitempty"`
	Message    string               `json:"message,omitempty"`
}

// CanonicalMessageRead is an inter-agent message read or wait.
type CanonicalMessageRead struct {
	ChannelID  string               `json:"channel_id,omitempty"`
	ThreadID   string               `json:"thread_id,omitempty"`
	MessageIDs []string             `json:"message_ids,omitempty"`
	Senders    []MessageParticipant `json:"senders,omitempty"`
	Wait       *bool                `json:"wait,omitempty"`
}

// StepMetrics are per-inference token and cost metrics.
type StepMetrics struct {
	InputTokens      *int64     `json:"input_tokens,omitempty"`
	OutputTokens     *int64     `json:"output_tokens,omitempty"`
	CacheReadTokens  *int64     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64     `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  *int64     `json:"reasoning_tokens,omitempty"`
	CostUSD          *float64   `json:"cost_usd,omitempty"`
	CostSource       string     `json:"cost_source,omitempty"`
	RetryCount       *int64     `json:"retry_count,omitempty"`
	DurationMS       *float64   `json:"duration_ms,omitempty"`
	ResponseID       string     `json:"response_id,omitempty"`
	Extensions       Extensions `json:"extensions,omitempty"`
}

// FinalMetrics are trajectory-level rollups.
type FinalMetrics struct {
	TotalInputTokens      *int64     `json:"total_input_tokens,omitempty"`
	TotalOutputTokens     *int64     `json:"total_output_tokens,omitempty"`
	TotalCacheReadTokens  *int64     `json:"total_cache_read_tokens,omitempty"`
	TotalCacheWriteTokens *int64     `json:"total_cache_write_tokens,omitempty"`
	TotalReasoningTokens  *int64     `json:"total_reasoning_tokens,omitempty"`
	TotalCostUSD          *float64   `json:"total_cost_usd,omitempty"`
	CostSource            string     `json:"cost_source,omitempty"`
	TotalSteps            *int       `json:"total_steps,omitempty"`
	TotalLLMCalls         *int       `json:"total_llm_calls,omitempty"`
	TotalDurationMS       *float64   `json:"total_duration_ms,omitempty"`
	Extensions            Extensions `json:"extensions,omitempty"`
}

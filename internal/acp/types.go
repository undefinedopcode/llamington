package acp

import (
	"encoding/json"
	"fmt"
	"time"
)

// Protocol version supported by this implementation.
const ProtocolVersion = "2024-11-05"

// FlexibleVersion can unmarshal from either a string or number.
// Some clients send protocolVersion as a number (e.g., 1) while
// others send it as a string (e.g., "2024-11-05").
type FlexibleVersion string

func (v *FlexibleVersion) UnmarshalJSON(data []byte) error {
	// Try string first
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*v = FlexibleVersion(s)
		return nil
	}
	// Try number
	var n json.Number
	if err := json.Unmarshal(data, &n); err == nil {
		*v = FlexibleVersion(n.String())
		return nil
	}
	return fmt.Errorf("protocolVersion must be string or number, got: %s", string(data))
}

func (v FlexibleVersion) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(v))
}

func (v FlexibleVersion) String() string {
	return string(v)
}

// FlexibleCommand can unmarshal from either a string or []string.
// Some clients send command as a single string with separate args,
// others send it as an array including args.
type FlexibleCommand []string

func (c *FlexibleCommand) UnmarshalJSON(data []byte) error {
	// Try string first
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*c = FlexibleCommand{s}
		return nil
	}
	// Try []string
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*c = FlexibleCommand(arr)
		return nil
	}
	return fmt.Errorf("command must be string or []string, got: %s", string(data))
}

func (c FlexibleCommand) MarshalJSON() ([]byte, error) {
	return json.Marshal([]string(c))
}

// FlexibleEnv can unmarshal from either a map[string]string or []string.
// Some clients send env as {"KEY": "value"}, others as ["KEY=value"].
type FlexibleEnv map[string]string

func (e *FlexibleEnv) UnmarshalJSON(data []byte) error {
	// Try map first
	var m map[string]string
	if err := json.Unmarshal(data, &m); err == nil {
		*e = FlexibleEnv(m)
		return nil
	}
	// Try []string (KEY=value format)
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*e = make(FlexibleEnv)
		for _, item := range arr {
			// Split on first '=' only
			for i := 0; i < len(item); i++ {
				if item[i] == '=' {
					(*e)[item[:i]] = item[i+1:]
					break
				}
			}
		}
		return nil
	}
	return fmt.Errorf("env must be map or []string, got: %s", string(data))
}

func (e FlexibleEnv) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string(e))
}

// Implementation describes an ACP implementation.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// --- Initialize ---

// InitializeRequest is sent by the client to start the connection.
type InitializeRequest struct {
	ProtocolVersion    FlexibleVersion     `json:"protocolVersion"`
	ClientCapabilities *ClientCapabilities `json:"clientCapabilities,omitempty"`
	ClientInfo         *Implementation     `json:"clientInfo,omitempty"`
}

// InitializeResponse is the agent's response to initialize.
type InitializeResponse struct {
	ProtocolVersion   string             `json:"protocolVersion"`
	AgentCapabilities *AgentCapabilities `json:"agentCapabilities,omitempty"`
	AgentInfo         *Implementation    `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod       `json:"authMethods"`
	// Model is the active model name at startup, surfaced so a UI can show
	// which model it is talking to before the first turn. Non-standard ACP
	// extension; standard clients ignore it.
	Model string `json:"model,omitempty"`
}

// ClientCapabilities declares what the client can do.
type ClientCapabilities struct {
	FS       *FileSystemCapability `json:"fs,omitempty"`
	Terminal bool                  `json:"terminal,omitempty"`
}

// FileSystemCapability describes filesystem capabilities.
type FileSystemCapability struct {
	ReadTextFile  bool `json:"readTextFile,omitempty"`
	WriteTextFile bool `json:"writeTextFile,omitempty"`
}

// AgentCapabilities declares what the agent supports.
type AgentCapabilities struct {
	LoadSession        bool                `json:"loadSession,omitempty"`
	MCPCapabilities    *MCPCapabilities    `json:"mcpCapabilities,omitempty"`
	PromptCapabilities *PromptCapabilities `json:"promptCapabilities,omitempty"`
	Commands           []SlashCommand      `json:"commands,omitempty"`
}

// SlashCommand describes a command the agent supports.
type SlashCommand struct {
	Name        string `json:"name"`                  // e.g., "clear", "help"
	Description string `json:"description,omitempty"` // what it does
	Args        string `json:"args,omitempty"`        // argument hint e.g., "<model-name>"
}

// MCPCapabilities describes MCP-related capabilities.
type MCPCapabilities struct {
	MCPServers bool `json:"mcpServers,omitempty"`
}

// PromptCapabilities describes prompt-related capabilities.
type PromptCapabilities struct {
	Text  bool `json:"text,omitempty"`
	Image bool `json:"image,omitempty"`
	Audio bool `json:"audio,omitempty"`
}

// AuthMethod describes an authentication method.
type AuthMethod struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

// --- Session ---

// SessionRAGConfig holds RAG settings forwarded from the client.
type SessionRAGConfig struct {
	Enabled        bool    `json:"enabled"`
	EmbeddingModel string  `json:"embeddingModel,omitempty"`
	MaxFragments   int     `json:"maxFragments,omitempty"`
	MinSimilarity  float32 `json:"minSimilarity,omitempty"`
	ChunkSize      int     `json:"chunkSize,omitempty"`
	// EmbeddingBackend/URL/APIKey forward the client's embedding engine choice
	// (ollama|voyage|openai-compat, endpoint, key) so sessions rebuilt on a
	// /model switch preserve the configured engine instead of reverting to
	// Ollama defaults.
	EmbeddingBackend string `json:"embeddingBackend,omitempty"`
	EmbeddingURL     string `json:"embeddingUrl,omitempty"`
	EmbeddingAPIKey  string `json:"embeddingApiKey,omitempty"`
}

// SessionAutoModeConfig holds auto-mode settings forwarded from the client.
// When Enabled is true, tool calls in the enabled kinds that are not
// auto-approved by a static stage (e.g. the bash prefix allowlist) are
// classified by an LLM risk assessor before falling through to the interactive
// permission dialog. The bash tool kind ("bash") is always included by default
// when EnabledKinds is empty.
type SessionAutoModeConfig struct {
	Enabled                  bool     `json:"enabled"`
	AssessorModel            string   `json:"assessorModel,omitempty"`
	AssessorProviderURL      string   `json:"assessorProviderUrl,omitempty"`
	AssessorAPIKey           string   `json:"assessorApiKey,omitempty"`
	TimeoutMs                int      `json:"timeoutMs,omitempty"`
	AllowConfidenceThreshold float64  `json:"allowConfidenceThreshold,omitempty"`
	DenyPatterns             []string `json:"denyPatterns,omitempty"`
	// EnabledKinds lists the tool names (e.g. "bash", "write", "edit",
	// "workflow_start", "artifact_create") eligible for LLM auto-approval.
	// Empty means only "bash" (backwards-compatible default). Destructive tools
	// (delete, memory_forget, artifact_delete, cron_delete, undo_edit) are
	// never auto-approved regardless of this list.
	EnabledKinds []string `json:"enabledKinds,omitempty"`
}

// SessionVisionProxyConfig holds vision-proxy settings forwarded from the
// client. When the active model lacks vision and Enabled is true, image
// attachments are captioned to text by CaptionModel before the main chat call.
type SessionVisionProxyConfig struct {
	Enabled            bool   `json:"enabled"`
	CaptionModel       string `json:"captionModel,omitempty"`
	CaptionProviderURL string `json:"captionProviderUrl,omitempty"`
	CaptionAPIKey      string `json:"captionApiKey,omitempty"`
	Prompt             string `json:"prompt,omitempty"`
	MaxImages          int    `json:"maxImages,omitempty"`
	AlwaysProxy        bool   `json:"alwaysProxy,omitempty"`
}

// NewSessionRequest creates a new session.
type NewSessionRequest struct {
	CWD                 string                    `json:"cwd"`
	MCPServers          []MCPServer               `json:"mcpServers,omitempty"`
	HiddenTools         []string                  `json:"hiddenTools,omitempty"`
	AllowedTools        []string                  `json:"allowedTools,omitempty"` // If non-empty, only these tools are advertised.
	MaxTurns            int                       `json:"maxTurns,omitempty"`
	RAG                 *SessionRAGConfig         `json:"rag,omitempty"`
	AllowedBashPrefixes []string                  `json:"allowedBashPrefixes,omitempty"`
	AutoMode            *SessionAutoModeConfig    `json:"autoMode,omitempty"`
	VisionProxy         *SessionVisionProxyConfig `json:"visionProxy,omitempty"`

	// SubagentDepth is the nesting depth of this session as a subagent: 0 for a
	// top-level session, 1 for a subagent spawned by the top level, 2 for a
	// subagent spawned by that subagent, and so on. The bridge's subagent tool
	// sets it so the child session's own subagent tool can enforce MaxSubagentDepth.
	// It is carried here (rather than a Go context value) because the child session
	// may live behind a JSON-RPC boundary (in-process pipe or external process)
	// that does not propagate context values.
	SubagentDepth int `json:"subagentDepth,omitempty"`

	// ExtraToolsTag is an opaque key that the bridge uses to look up extra
	// in-process tool closures (agent.Tool with Handler funcs) that can't
	// cross the JSON-RPC boundary. The subagent runner registers them under
	// this tag before creating the session; SetupSession looks them up and
	// appends them after the allowlist filter. Empty = no extra tools.
	// Workflow-only; never set by interactive sessions.
	ExtraToolsTag string `json:"extraToolsTag,omitempty"`

	// Skills names skills to load into the session before its first prompt
	// (subagents and workflow steps). An unknown name fails session/new.
	Skills []string `json:"skills,omitempty"`
}

// NewSessionResponse returns the created session.
type NewSessionResponse struct {
	SessionID string            `json:"sessionId"`
	Modes     *SessionModeState `json:"modes,omitempty"`
	// Commands are slash commands particular to this session (its skills),
	// offered alongside the agent's built-in commands from initialize.
	Commands []SlashCommand `json:"commands,omitempty"`
}

// MCPServer describes an MCP server configuration from the client.
type MCPServer struct {
	// For stdio transport
	Command FlexibleCommand `json:"command,omitempty"`
	Args    []string        `json:"args,omitempty"`
	Env     FlexibleEnv     `json:"env,omitempty"`
	Type    string          `json:"type,omitempty"` // "stdio" or "http"
	// For HTTP transport
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Common
	Name string `json:"name,omitempty"`
}

// FullCommand returns the command with args appended.
func (m MCPServer) FullCommand() []string {
	if len(m.Command) == 0 {
		return nil
	}
	result := make([]string, 0, len(m.Command)+len(m.Args))
	result = append(result, m.Command...)
	result = append(result, m.Args...)
	return result
}

// SessionModeState describes available modes.
type SessionModeState struct {
	AvailableModes []SessionMode `json:"availableModes,omitempty"`
	CurrentModeID  string        `json:"currentModeId,omitempty"`
}

// SessionMode describes a single mode.
type SessionMode struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
}

// --- Prompt ---

// PromptRequest sends a prompt to the agent.
type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// PromptResponse returns when the prompt completes.
type PromptResponse struct {
	StopReason StopReason `json:"stopReason"`
}

// SessionLoadRequest loads conversation history into a session.
type SessionLoadRequest struct {
	SessionID string           `json:"sessionId"`
	Messages  []ContextMessage `json:"messages"`
}

// SessionListRequest lists resumable sessions for a project. SessionID is the
// caller's current session; its CWD selects the transcript project folder and
// is excluded from the results (you can't resume the session you're in).
type SessionListRequest struct {
	SessionID string `json:"sessionId"`
}

// SessionSummary describes a resumable transcript session, mirroring
// transcript.SessionInfo.
type SessionSummary struct {
	ID        string    `json:"id"`
	StartTime time.Time `json:"startTime"`
	Preview   string    `json:"preview"`
}

// SessionListResponse is the result of session/list.
type SessionListResponse struct {
	Sessions []SessionSummary `json:"sessions"`
}

// SessionGetRequest loads the full conversation transcript for a session id.
type SessionGetRequest struct {
	SessionID string `json:"sessionId"` // session to load (NOT the caller's)
}

// SessionGetResponse is the result of session/load. Messages are in
// transcript.ConversationMessage form, ready to feed to session/load_context.
type SessionGetResponse struct {
	Messages []ContextMessage `json:"messages"`
}

// ContextMessage is a message for context restoration.
type ContextMessage struct {
	Role    string `json:"role"` // "user", "assistant", or "tool"
	Content string `json:"content,omitempty"`
	// For tool messages
	ToolName   string `json:"toolName,omitempty"`
	ToolInput  string `json:"toolInput,omitempty"`
	ToolOutput string `json:"toolOutput,omitempty"`
}

// ContentBlock represents content in a prompt.
type ContentBlock struct {
	Type string `json:"type"` // "text", "image", "resource", etc.
	Text string `json:"text,omitempty"`
	// For images
	Source *ImageSource `json:"source,omitempty"`
	// For resources
	Resource *ResourceData `json:"resource,omitempty"`
}

// ImageSource for image content.
type ImageSource struct {
	Type      string `json:"type"` // "base64"
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// ResourceData for resource content.
type ResourceData struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
}

// StopReason indicates why a prompt turn ended.
type StopReason string

const (
	StopReasonEndTurn         StopReason = "end_turn"
	StopReasonMaxTokens       StopReason = "max_tokens"
	StopReasonMaxTurnRequests StopReason = "max_turn_requests"
	StopReasonRefusal         StopReason = "refusal"
	StopReasonCancelled       StopReason = "cancelled"
)

// --- Session Update (notification to client) ---

// SessionUpdateNotification streams updates to the client.
type SessionUpdateNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// SessionUpdate is a polymorphic update type.
// The sessionUpdate field is the discriminator per ACP spec.
// For tool_call updates, the ToolCallUpdate fields are flattened into this struct.
type SessionUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	// Content is polymorphic: ContentBlock for agent_message_chunk, []ToolCallContent for tool_call
	Content any `json:"content,omitempty"`
	// Tool call fields (flattened, not nested)
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	Kind       ToolKind        `json:"kind,omitempty"`
	Status     ToolStatus      `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`
	// Context info fields (for context_info updates)
	EstimatedTokens int    `json:"estimatedTokens,omitempty"`
	MaxTokens       int    `json:"maxTokens,omitempty"`
	Model           string `json:"model,omitempty"`
}

// ToolCallContent wraps content for tool call updates.
type ToolCallContent struct {
	Type    string        `json:"type"` // "content", "diff", or "terminal"
	Content *ContentBlock `json:"content,omitempty"`
}

// Update types
const (
	UpdateTypeToolCall          = "tool_call"
	UpdateTypeToolCallUpdate    = "tool_call_update"
	UpdateTypeAgentMessage      = "agent_message"
	UpdateTypeAgentMessageChunk = "agent_message_chunk"
	UpdateTypeCommandOutput     = "command_output"
	UpdateTypeContextInfo       = "context_info"
	UpdateTypePlanUpdate        = "plan_update"
)

// PlanUpdate is the payload carried in SessionUpdate.Content for a
// "plan_update" update. It mirrors the planner.Plan shape so a client can
// render the active plan without parsing tool output text. A nil/empty plan
// (Title == "" and no steps) signals that the plan was cleared.
type PlanUpdate struct {
	Title string           `json:"title"`
	Steps []PlanUpdateStep `json:"steps"`
}

// PlanUpdateStep is one step in a PlanUpdate.
type PlanUpdateStep struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
}

// ToolCallUpdate sent when a tool is called.
type ToolCallUpdate struct {
	ToolCallID string            `json:"toolCallId"`
	Title      string            `json:"title,omitempty"`
	Kind       ToolKind          `json:"kind,omitempty"`
	Status     ToolStatus        `json:"status"`
	Content    []ToolCallContent `json:"content,omitempty"`
	RawInput   json.RawMessage   `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage   `json:"rawOutput,omitempty"`
}

// ToolKind categorizes tool types.
type ToolKind string

const (
	ToolKindRead    ToolKind = "read"
	ToolKindEdit    ToolKind = "edit"
	ToolKindDelete  ToolKind = "delete"
	ToolKindExecute ToolKind = "execute"
	ToolKindFetch   ToolKind = "fetch"
	ToolKindSearch  ToolKind = "search"
	ToolKindOther   ToolKind = "other"
)

// ToolStatus indicates tool execution state.
type ToolStatus string

const (
	ToolStatusPending    ToolStatus = "pending"
	ToolStatusInProgress ToolStatus = "in_progress"
	ToolStatusCompleted  ToolStatus = "completed"
	ToolStatusFailed     ToolStatus = "failed"
)

// AgentMessageChunk is no longer needed - use ContentBlock directly.

// --- Permissions ---

// RequestPermissionRequest asks the client for permission.
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallInfo       `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// RequestPermissionResponse is the client's decision.
type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// ToolCallInfo describes a tool being called.
type ToolCallInfo struct {
	ToolCallID string   `json:"toolCallId"`
	Name       string   `json:"name"`
	Title      string   `json:"title,omitempty"`
	Kind       ToolKind `json:"kind,omitempty"`
	RawInput   string   `json:"rawInput,omitempty"`
}

// PermissionOption is a choice presented to the user.
type PermissionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Standard permission option IDs.
const (
	PermissionAllowOnce    = "allow_once"
	PermissionAllowAlways  = "allow_always"
	PermissionAllowCommand = "allow_command"
	PermissionAllowPath    = "allow_path"
	PermissionAllowFolder  = "allow_folder"
	PermissionRejectOnce   = "reject_once"
	PermissionRejectAlways = "reject_always"
)

// PermissionOutcome is the result of a permission request.
type PermissionOutcome struct {
	Type     string `json:"type"` // "selected" or "cancelled"
	OptionID string `json:"optionId,omitempty"`
}

// PermissionRuleInfo summarizes one cached permission decision for display.
type PermissionRuleInfo struct {
	Kind      string `json:"kind"`      // tool kind (execute, edit, ...)
	MatchType string `json:"matchType"` // blanket, command, path, folder
	Pattern   string `json:"pattern,omitempty"`
	Allowed   bool   `json:"allowed"`
}

// ListPermissionsResponse returns a session's cached permission rules.
type ListPermissionsResponse struct {
	Rules []PermissionRuleInfo `json:"rules"`
}

// ClearPermissionsResponse reports how many cached rules were removed.
type ClearPermissionsResponse struct {
	Cleared int `json:"cleared"`
}

// --- File System ---

// ReadTextFileRequest reads a file.
type ReadTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

// ReadTextFileResponse returns file contents.
type ReadTextFileResponse struct {
	Content string `json:"content"`
}

// WriteTextFileRequest writes a file.
type WriteTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

// WriteTextFileResponse confirms the write.
type WriteTextFileResponse struct {
	// Empty on success
}

// --- Terminal ---

// TerminalCreateRequest creates a terminal.
type TerminalCreateRequest struct {
	SessionID       string            `json:"sessionId"`
	Command         string            `json:"command"`
	Args            []string          `json:"args,omitempty"`
	CWD             string            `json:"cwd,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	OutputByteLimit *int              `json:"outputByteLimit,omitempty"`
}

// TerminalCreateResponse returns the terminal ID.
type TerminalCreateResponse struct {
	TerminalID string `json:"terminalId"`
}

// TerminalOutputRequest gets terminal output.
type TerminalOutputRequest struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

// TerminalOutputResponse returns current output.
type TerminalOutputResponse struct {
	Output   string `json:"output"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

// TerminalWaitForExitRequest waits for terminal to exit.
type TerminalWaitForExitRequest struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
	TimeoutMS  *int   `json:"timeoutMs,omitempty"`
}

// TerminalWaitForExitResponse returns after exit.
type TerminalWaitForExitResponse struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exitCode"`
}

// TerminalKillRequest kills a terminal.
type TerminalKillRequest struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

// TerminalKillResponse confirms the kill.
type TerminalKillResponse struct {
	// Empty on success
}

// TerminalReleaseRequest releases terminal resources.
type TerminalReleaseRequest struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

// TerminalReleaseResponse confirms release.
type TerminalReleaseResponse struct {
	// Empty on success
}

// --- Task ---

// TaskStartRequest starts a background task.
type TaskStartRequest struct {
	SessionID string            `json:"sessionId"`
	Command   string            `json:"command"`
	Args      []string          `json:"args,omitempty"`
	CWD       string            `json:"cwd,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Name      string            `json:"name,omitempty"`
}

// TaskStartResponse returns the task ID.
type TaskStartResponse struct {
	TaskID string `json:"taskId"`
}

// TaskListResponse lists all tasks.
type TaskListResponse struct {
	Tasks []TaskInfo `json:"tasks"`
}

// TaskInfo describes a task.
type TaskInfo struct {
	TaskID    string `json:"taskId"`
	Name      string `json:"name,omitempty"`
	Command   string `json:"command"`
	StartedAt int64  `json:"startedAt"`
	Running   bool   `json:"running"`
	ExitCode  *int   `json:"exitCode,omitempty"`
}

// TaskLogsRequest gets task logs.
type TaskLogsRequest struct {
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
}

// TaskLogsResponse returns task output.
type TaskLogsResponse struct {
	Output   string `json:"output"`
	Running  bool   `json:"running"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

// TaskReadRequest reads new output from a task since the last read.
type TaskReadRequest struct {
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
}

// TaskReadResponse returns new output from a task.
type TaskReadResponse struct {
	Output   string `json:"output"`
	Running  bool   `json:"running"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

// TaskInputRequest sends input to a running task's stdin.
type TaskInputRequest struct {
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
	Input     string `json:"input"`
}

// TaskInputResponse confirms the input was sent.
type TaskInputResponse struct{}

// TaskStopRequest stops a task.
type TaskStopRequest struct {
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
}

// TaskStopResponse confirms the stop.
type TaskStopResponse struct {
	// Empty on success
}

// TaskReleaseRequest releases task resources.
type TaskReleaseRequest struct {
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
}

// TaskReleaseResponse confirms release.
type TaskReleaseResponse struct {
	// Empty on success
}

// --- Ask User Question ---

// AskUserQuestionRequest asks the user a structured question.
type AskUserQuestionRequest struct {
	SessionID string         `json:"sessionId"`
	Questions []UserQuestion `json:"questions"`
}

// UserQuestion describes a single question with options.
type UserQuestion struct {
	Question    string               `json:"question"`
	Header      string               `json:"header"`
	MultiSelect bool                 `json:"multiSelect"`
	Options     []UserQuestionOption `json:"options"`
}

// UserQuestionOption is a choice for a question.
type UserQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// AskUserQuestionResponse is the user's answer.
type AskUserQuestionResponse struct {
	Answers   map[string]string `json:"answers,omitempty"`
	Cancelled bool              `json:"cancelled,omitempty"`
}

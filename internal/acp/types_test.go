package acp

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// --- Flexible* polymorphic unmarshalers -------------------------------------

func TestFlexibleVersion_Unmarshal(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"string form", `"2024-11-05"`, "2024-11-05"},
		{"number form", `1`, "1"},
		{"float form", `2.5`, "2.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v FlexibleVersion
			if err := json.Unmarshal([]byte(tt.input), &v); err != nil {
				t.Fatalf("unmarshal %s: %v", tt.input, err)
			}
			if v.String() != tt.want {
				t.Errorf("got %q, want %q", v.String(), tt.want)
			}
		})
	}

	// Invalid types must error.
	var v FlexibleVersion
	if err := json.Unmarshal([]byte(`{"x":1}`), &v); err == nil {
		t.Error("expected error unmarshaling object into FlexibleVersion")
	}
}

func TestFlexibleVersion_MarshalRoundTrip(t *testing.T) {
	// FlexibleVersion always marshals as a string.
	v := FlexibleVersion("2024-11-05")
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(data) != `"2024-11-05"` {
		t.Errorf("marshal = %s, want quoted string", data)
	}
}

func TestFlexibleCommand_Unmarshal(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  FlexibleCommand
	}{
		{"single string", `"node"`, FlexibleCommand{"node"}},
		{"array", `["node","server.js"]`, FlexibleCommand{"node", "server.js"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c FlexibleCommand
			if err := json.Unmarshal([]byte(tt.input), &c); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !reflect.DeepEqual(c, tt.want) {
				t.Errorf("got %v, want %v", c, tt.want)
			}
		})
	}

	var c FlexibleCommand
	if err := json.Unmarshal([]byte(`42`), &c); err == nil {
		t.Error("expected error unmarshaling number into FlexibleCommand")
	}
}

func TestFlexibleEnv_Unmarshal(t *testing.T) {
	t.Run("map form", func(t *testing.T) {
		var e FlexibleEnv
		if err := json.Unmarshal([]byte(`{"KEY":"value","A":"b"}`), &e); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if e["KEY"] != "value" || e["A"] != "b" {
			t.Errorf("map form got %v", e)
		}
	})

	t.Run("array KEY=value form", func(t *testing.T) {
		var e FlexibleEnv
		// Value contains an '=' to verify only the first '=' splits.
		if err := json.Unmarshal([]byte(`["KEY=value","PAIR=a=b"]`), &e); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if e["KEY"] != "value" {
			t.Errorf("KEY = %q, want value", e["KEY"])
		}
		if e["PAIR"] != "a=b" {
			t.Errorf("PAIR = %q, want a=b (split on first = only)", e["PAIR"])
		}
	})

	var e FlexibleEnv
	if err := json.Unmarshal([]byte(`5`), &e); err == nil {
		t.Error("expected error unmarshaling number into FlexibleEnv")
	}
}

// --- MCPServer.FullCommand --------------------------------------------------

func TestMCPServer_FullCommand(t *testing.T) {
	tests := []struct {
		name string
		srv  MCPServer
		want []string
	}{
		{"empty", MCPServer{}, nil},
		{"command only", MCPServer{Command: FlexibleCommand{"node"}}, []string{"node"}},
		{
			"command plus args",
			MCPServer{Command: FlexibleCommand{"node"}, Args: []string{"server.js", "--port", "3000"}},
			[]string{"node", "server.js", "--port", "3000"},
		},
		{
			"command already includes args",
			MCPServer{Command: FlexibleCommand{"node", "server.js"}},
			[]string{"node", "server.js"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.srv.FullCommand()
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("FullCommand() = %v, want %v", got, tt.want)
			}
		})
	}
}

// --- SessionUpdate content polymorphism -------------------------------------

func TestSessionUpdate_MarshalAgentMessageChunk(t *testing.T) {
	u := SessionUpdate{
		SessionUpdate: UpdateTypeAgentMessageChunk,
		Content: ContentBlock{
			Type: "text",
			Text: "hello world",
		},
	}
	data, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// The discriminator and nested content must survive marshaling. Empty
	// tool-call fields (omitempty) must be absent.
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(data, &generic); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if string(generic["sessionUpdate"]) != `"agent_message_chunk"` {
		t.Errorf("sessionUpdate discriminator = %s", generic["sessionUpdate"])
	}
	if _, present := generic["toolCallId"]; present {
		t.Error("empty toolCallId should be omitted")
	}
	var content ContentBlock
	if err := json.Unmarshal(generic["content"], &content); err != nil {
		t.Fatalf("content unmarshal: %v", err)
	}
	if content.Text != "hello world" || content.Type != "text" {
		t.Errorf("content round-trip = %+v", content)
	}
}

func TestSessionUpdate_UnmarshalToolCallFlattened(t *testing.T) {
	// Tool-call updates flatten their fields directly onto SessionUpdate rather
	// than nesting them under a "toolCall" key.
	raw := `{
		"sessionUpdate": "tool_call",
		"toolCallId": "abc-123",
		"title": "bash",
		"kind": "execute",
		"status": "in_progress",
		"rawInput": {"command":"ls"}
	}`
	var u SessionUpdate
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if u.SessionUpdate != UpdateTypeToolCall {
		t.Errorf("SessionUpdate = %q, want tool_call", u.SessionUpdate)
	}
	if u.ToolCallID != "abc-123" {
		t.Errorf("ToolCallID = %q", u.ToolCallID)
	}
	if u.Kind != ToolKindExecute {
		t.Errorf("Kind = %q, want execute", u.Kind)
	}
	if u.Status != ToolStatusInProgress {
		t.Errorf("Status = %q, want in_progress", u.Status)
	}
	if string(u.RawInput) != `{"command":"ls"}` {
		t.Errorf("RawInput = %s", u.RawInput)
	}
}

func TestSessionUpdate_ContextInfo(t *testing.T) {
	u := SessionUpdate{
		SessionUpdate:   UpdateTypeContextInfo,
		EstimatedTokens: 1234,
		MaxTokens:       8192,
	}
	data, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back SessionUpdate
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.EstimatedTokens != 1234 || back.MaxTokens != 8192 {
		t.Errorf("context info round-trip = %+v", back)
	}
}

// --- ToolCallUpdate ---------------------------------------------------------

func TestToolCallUpdate_RoundTrip(t *testing.T) {
	orig := ToolCallUpdate{
		ToolCallID: "id-1",
		Title:      "read",
		Kind:       ToolKindRead,
		Status:     ToolStatusCompleted,
		Content: []ToolCallContent{
			{
				Type: "content",
				Content: &ContentBlock{
					Type: "text",
					Text: "file body",
				},
			},
		},
		RawInput:  json.RawMessage(`{"path":"/etc/hosts"}`),
		RawOutput: json.RawMessage(`{"text":"file body"}`),
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back ToolCallUpdate
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.ToolCallID != orig.ToolCallID || back.Kind != orig.Kind || back.Status != orig.Status {
		t.Errorf("scalar round-trip mismatch: %+v", back)
	}
	if len(back.Content) != 1 || back.Content[0].Content == nil || back.Content[0].Content.Text != "file body" {
		t.Errorf("content round-trip mismatch: %+v", back.Content)
	}
}

func TestToolCallUpdate_StatusRequired(t *testing.T) {
	// Status has no omitempty, so a zero-value ToolCallUpdate still serializes
	// the status field (empty string). This documents the wire contract.
	data, err := json.Marshal(ToolCallUpdate{ToolCallID: "x"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(data, &generic); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := generic["status"]; !ok {
		t.Error("status field must always be present on ToolCallUpdate")
	}
}

// --- Session config round-trips ---------------------------------------------

func TestSessionRAGConfig_RoundTrip(t *testing.T) {
	orig := SessionRAGConfig{
		Enabled:        true,
		EmbeddingModel: "nomic-embed-text",
		MaxFragments:   3,
		MinSimilarity:  0.42,
		ChunkSize:      2000,
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back SessionRAGConfig
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(orig, back) {
		t.Errorf("RAG config round-trip: got %+v, want %+v", back, orig)
	}
}

func TestSessionAutoModeConfig_RoundTrip(t *testing.T) {
	orig := SessionAutoModeConfig{
		Enabled:                  true,
		AssessorModel:            "ollama:granite",
		AssessorProviderURL:      "http://localhost:11434",
		AssessorAPIKey:           "secret",
		TimeoutMs:                5000,
		AllowConfidenceThreshold: 0.8,
		DenyPatterns:             []string{"rm -rf", "dd if="},
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back SessionAutoModeConfig
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(orig, back) {
		t.Errorf("auto-mode config round-trip: got %+v, want %+v", back, orig)
	}
}

func TestNewSessionRequest_RoundTrip(t *testing.T) {
	orig := NewSessionRequest{
		CWD:                 "/home/user/proj",
		HiddenTools:         []string{"undo"},
		MaxTurns:            10,
		AllowedBashPrefixes: []string{"go build", "git status"},
		RAG:                 &SessionRAGConfig{Enabled: true, MaxFragments: 2},
		AutoMode:            &SessionAutoModeConfig{Enabled: true, AssessorModel: "m"},
		MCPServers: []MCPServer{
			{Name: "srv", Command: FlexibleCommand{"node"}, Type: "stdio"},
		},
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back NewSessionRequest
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(orig, back) {
		t.Errorf("NewSessionRequest round-trip: got %+v, want %+v", back, orig)
	}
}

// --- Permission info types --------------------------------------------------

func TestListPermissionsResponse_RoundTrip(t *testing.T) {
	orig := ListPermissionsResponse{
		Rules: []PermissionRuleInfo{
			{Kind: "execute", MatchType: "blanket", Allowed: true},
			{Kind: "edit", MatchType: "path", Pattern: "/tmp/x", Allowed: false},
		},
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back ListPermissionsResponse
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(orig, back) {
		t.Errorf("round-trip mismatch: got %+v, want %+v", back, orig)
	}
}

// --- Method-name constant sanity --------------------------------------------

func TestMethodConstants_Values(t *testing.T) {
	// A handful of load-bearing method names must have their exact wire value:
	// these strings are the JSON-RPC dispatch keys.
	checks := map[string]string{
		MethodInitialize:              "initialize",
		MethodSessionNew:              "session/new",
		MethodSessionPrompt:           "session/prompt",
		MethodSessionCancel:           "session/cancel",
		MethodSessionGetPrompt:        "session/get_system_prompt",
		MethodSessionSetPrompt:        "session/set_system_prompt",
		MethodSessionListPermissions:  "session/list_permissions",
		MethodSessionClearPermissions: "session/clear_permissions",
		MethodSessionUpdate:           "session/update",
	}
	for got, want := range checks {
		if got != want {
			t.Errorf("method constant = %q, want %q", got, want)
		}
	}
}

func TestMethodConstants_Unique(t *testing.T) {
	// No two dispatch keys may collide, or one handler would shadow another.
	all := []string{
		MethodInitialize, MethodAuthenticate, MethodSessionNew, MethodSessionLoad,
		MethodSessionLoadContext, MethodSessionPrompt, MethodSessionCancel,
		MethodSessionSetMode, MethodSessionGetPrompt, MethodSessionSetPrompt,
		MethodSessionListPermissions, MethodSessionClearPermissions,
		MethodSessionUpdate, MethodSessionRequestPermission, MethodFSReadTextFile,
		MethodFSWriteTextFile, MethodTerminalCreate, MethodTerminalOutput,
		MethodTerminalWaitForExit, MethodTerminalKill, MethodTerminalRelease,
		MethodTaskStart, MethodTaskList, MethodTaskStop, MethodTaskLogs,
		MethodTaskRead, MethodTaskInput, MethodTaskRelease, MethodSessionAskUserQuestion,
	}
	seen := make(map[string]bool, len(all))
	for _, m := range all {
		if m == "" {
			t.Error("empty method constant")
			continue
		}
		if seen[m] {
			t.Errorf("duplicate method constant: %q", m)
		}
		seen[m] = true
	}
}

// --- ACP error constructors -------------------------------------------------

func TestErrorConstructors(t *testing.T) {
	rid := jsonrpc.NewNumberID(7)
	id := &rid

	if resp := NewSessionNotFoundError(id, "sess-9"); resp.Error == nil ||
		resp.Error.Code != ErrSessionNotFound {
		t.Errorf("session-not-found code = %v, want %d", resp.Error, ErrSessionNotFound)
	} else if resp.Error.Message != "Session not found: sess-9" {
		t.Errorf("session-not-found message = %q", resp.Error.Message)
	}

	if resp := NewAuthRequiredError(id); resp.Error == nil || resp.Error.Code != ErrAuthRequired {
		t.Errorf("auth-required code mismatch: %v", resp.Error)
	}

	if resp := NewPermissionDeniedError(id, "no"); resp.Error == nil ||
		resp.Error.Code != ErrPermissionDenied {
		t.Errorf("permission-denied code mismatch: %v", resp.Error)
	}
}

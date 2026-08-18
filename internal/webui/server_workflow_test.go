package webui

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/workflows"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// fakeWorkflowStore is a minimal WorkflowStore for intercept testing.
type fakeWorkflowStore struct {
	enabled   bool
	instances map[string]*workflows.Instance
}

func (f *fakeWorkflowStore) Open(context.Context, string) error { return nil }
func (f *fakeWorkflowStore) Enabled() bool                      { return f.enabled }
func (f *fakeWorkflowStore) Diagnostic() string                 { return "fake" }
func (f *fakeWorkflowStore) Start(context.Context, workflows.StartArgs) (*workflows.Instance, error) {
	return nil, nil
}
func (f *fakeWorkflowStore) Status(_ context.Context, id string) (*workflows.Instance, error) {
	if inst, ok := f.instances[id]; ok {
		return inst, nil
	}
	return nil, &statusErr{msg: "not found: " + id}
}
func (f *fakeWorkflowStore) List(context.Context) ([]workflows.Summary, error) {
	out := make([]workflows.Summary, 0, len(f.instances))
	for _, inst := range f.instances {
		out = append(out, workflows.Summary{
			ID:           inst.ID,
			Definition:   inst.Definition,
			Status:       inst.Status,
			CurrentState: inst.CurrentState,
			CreatedAt:    inst.CreatedAt,
			UpdatedAt:    inst.UpdatedAt,
		})
	}
	return out, nil
}
func (f *fakeWorkflowStore) Cancel(context.Context, string) error { return nil }

type statusErr struct{ msg string }

func (e *statusErr) Error() string { return e.msg }

// encodeRequest builds a JSON-RPC request with a numeric id.
func encodeRequest(t *testing.T, id int64, method string, params any) []byte {
	t.Helper()
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal params: %v", err)
		}
		rawParams = b
	}
	type req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      int64           `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}
	b, err := json.Marshal(req{JSONRPC: "2.0", ID: id, Method: method, Params: rawParams})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return b
}

// decodeResponse parses a JSON-RPC response captured by the ws writer.
func decodeResponse(t *testing.T, data []byte) *jsonrpc.Response {
	t.Helper()
	var resp jsonrpc.Response
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatalf("unmarshal response: %v\nraw: %s", err, string(data))
	}
	return &resp
}

func TestInterceptWorkflowBrowserPassThrough(t *testing.T) {
	s := &Server{workflowStore: &fakeWorkflowStore{enabled: true}}
	var written []byte
	wsWrite := func(_ int, data []byte) error { written = data; return nil }

	// A non-workflow request must not be intercepted.
	handled, err := s.interceptWorkflowBrowser(context.Background(), wsWrite, encodeRequest(t, 1, "session/prompt", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if handled {
		t.Fatalf("non-workflow request should pass through, got handled=true")
	}
	if written != nil {
		t.Fatalf("non-workflow request should not produce a response, got: %s", string(written))
	}
}

func TestInterceptWorkflowBrowserDisabledPassThrough(t *testing.T) {
	// Disabled store → no interception even for workflow methods.
	s := &Server{workflowStore: &fakeWorkflowStore{enabled: false}}
	wsWrite := func(int, []byte) error { return nil }
	handled, err := s.interceptWorkflowBrowser(context.Background(), wsWrite, encodeRequest(t, 1, workflows.ToolList, nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if handled {
		t.Fatalf("disabled store should not intercept workflow_list")
	}
}

func TestInterceptWorkflowBrowserList(t *testing.T) {
	store := &fakeWorkflowStore{enabled: true, instances: map[string]*workflows.Instance{
		"wf_a": {ID: "wf_a", Definition: "board-dev-loop", Status: workflows.StatusRunning, CurrentState: "sync"},
		"wf_b": {ID: "wf_b", Definition: "triage", Status: workflows.StatusSucceeded, CurrentState: "done"},
	}}
	s := &Server{workflowStore: store}
	var written []byte
	wsWrite := func(_ int, data []byte) error { written = data; return nil }

	handled, err := s.interceptWorkflowBrowser(context.Background(), wsWrite, encodeRequest(t, 7, workflows.ToolList, nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatalf("workflow_list should be intercepted")
	}
	resp := decodeResponse(t, written)
	if resp.Error != nil {
		t.Fatalf("expected result, got error: %s", resp.Error.Message)
	}
	var body struct {
		Instances []workflows.Summary `json:"instances"`
	}
	b, _ := json.Marshal(resp.Result)
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(body.Instances) != 2 {
		t.Fatalf("expected 2 instances, got %d", len(body.Instances))
	}
}

func TestInterceptWorkflowBrowserStatus(t *testing.T) {
	inst := &workflows.Instance{
		ID:           "wf_a",
		Definition:   "board-dev-loop",
		Status:       workflows.StatusRunning,
		CurrentState: "sync",
		History:      []workflows.StepLog{{State: "triage", NextState: "sync"}},
	}
	store := &fakeWorkflowStore{enabled: true, instances: map[string]*workflows.Instance{"wf_a": inst}}
	s := &Server{workflowStore: store}
	var written []byte
	wsWrite := func(_ int, data []byte) error { written = data; return nil }

	handled, err := s.interceptWorkflowBrowser(context.Background(), wsWrite,
		encodeRequest(t, 9, workflows.ToolStatus, map[string]any{"id": "wf_a"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatalf("workflow_status should be intercepted")
	}
	resp := decodeResponse(t, written)
	if resp.Error != nil {
		t.Fatalf("expected result, got error: %s", resp.Error.Message)
	}
	var body struct {
		Instance *workflows.Instance `json:"instance"`
	}
	b, _ := json.Marshal(resp.Result)
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if body.Instance == nil || body.Instance.ID != "wf_a" {
		t.Fatalf("expected instance wf_a, got %+v", body.Instance)
	}
}

func TestInterceptWorkflowBrowserStatusError(t *testing.T) {
	// Missing id → store returns an error → intercept returns a JSON-RPC error.
	store := &fakeWorkflowStore{enabled: true, instances: map[string]*workflows.Instance{}}
	s := &Server{workflowStore: store}
	var written []byte
	wsWrite := func(_ int, data []byte) error { written = data; return nil }

	handled, err := s.interceptWorkflowBrowser(context.Background(), wsWrite,
		encodeRequest(t, 11, workflows.ToolStatus, map[string]any{"id": "missing"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatalf("workflow_status should be intercepted even on store error")
	}
	resp := decodeResponse(t, written)
	if resp.Error == nil {
		t.Fatalf("expected a JSON-RPC error for missing instance, got result: %v", string(written))
	}
}
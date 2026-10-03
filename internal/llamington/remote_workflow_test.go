package llamington

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/remote"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// remoteWfStore is the smallest WorkflowStore the poll can read.
type remoteWfStore struct {
	summaries []workflows.Summary
	cancelled []string
}

func (f *remoteWfStore) Open(context.Context, string) error { return nil }
func (f *remoteWfStore) Enabled() bool                      { return true }
func (f *remoteWfStore) Diagnostic() string                 { return "fake" }
func (f *remoteWfStore) Start(context.Context, workflows.StartArgs) (*workflows.Instance, error) {
	return nil, errors.New("not in the fake")
}
func (f *remoteWfStore) Status(_ context.Context, id string) (*workflows.Instance, error) {
	for _, s := range f.summaries {
		if s.ID == id {
			return &workflows.Instance{ID: s.ID, Definition: s.Definition, Status: s.Status, CurrentState: s.CurrentState}, nil
		}
	}
	return nil, errors.New("not found")
}
func (f *remoteWfStore) List(context.Context) ([]workflows.Summary, error) {
	return append([]workflows.Summary(nil), f.summaries...), nil
}
func (f *remoteWfStore) Cancel(_ context.Context, id string) error {
	f.cancelled = append(f.cancelled, id)
	return nil
}

func remoteWorkflowTestModel(t *testing.T) (Model, *remoteWfStore, *remote.Hub) {
	t.Helper()
	m, _ := remoteTestModel()
	// The hub reports role and client changes onto the model's channel; the
	// test model needs one or those sends block forever.
	m.teaChan = make(chan tea.Msg, 100)
	store := &remoteWfStore{summaries: []workflows.Summary{
		{ID: "wf_1", Definition: "triage", Status: workflows.StatusRunning, CurrentState: "scan", CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}}
	m.stores.Workflows = store
	dir := t.TempDir()
	secrets, err := remote.LoadOrCreateSecrets(filepath.Join(dir, "remote.json"))
	if err != nil {
		t.Fatal(err)
	}
	hub := remote.New(remote.Config{Listen: "127.0.0.1:0"}, secrets, filepath.Join(dir, "remote.json"), nil)
	m.SetRemote(hub)
	return m, store, hub
}

// TestPhoneAttachStartsWorkflowPoll checks the first attached phone starts
// the poll, the poll hands the store's list to the hub, and the chain stops
// once no phone is attached.
func TestPhoneAttachStartsWorkflowPoll(t *testing.T) {
	m, store, hub := remoteWorkflowTestModel(t)

	mm, cmd := m.Update(RemoteClientsMsg{N: 1})
	m = mm.(Model)
	if !m.remoteWfPolling || cmd == nil {
		t.Fatal("a phone attaching did not start the workflow poll")
	}

	// Run the immediate tick the start scheduled.
	m = update(m, RemoteWorkflowPollMsg{Gen: m.remoteWfPollGen})
	got := hub.Sessions()[0].Workflows
	if len(got) != 1 || got[0].ID != "wf_1" || got[0].Status != "running" {
		t.Errorf("hub holds %+v after the poll, want the store's running instance", got)
	}

	// The store moves on; the next tick picks it up.
	store.summaries[0].Status = workflows.StatusSucceeded
	m = update(m, RemoteWorkflowPollMsg{Gen: m.remoteWfPollGen})
	if got := hub.Sessions()[0].Workflows; got[0].Status != "succeeded" {
		t.Errorf("hub holds status %q after the second poll", got[0].Status)
	}

	// A stale generation is ignored; no phones ends the chain.
	m = update(m, RemoteWorkflowPollMsg{Gen: m.remoteWfPollGen - 1})
	m = update(m, RemoteClientsMsg{N: 0})
	m = update(m, RemoteWorkflowPollMsg{Gen: m.remoteWfPollGen})
	if m.remoteWfPolling {
		t.Error("the poll kept running with no phone attached")
	}
}

// TestRemoteWorkflowCallbacksUseTheStore checks the detail and cancel the
// phone asks for come straight from the store.
func TestRemoteWorkflowCallbacksUseTheStore(t *testing.T) {
	_, store, hub := remoteWorkflowTestModel(t)
	if _, err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	defer hub.Stop()

	// The wire path is covered by the remote package's tests; here the
	// callbacks the model installed are exercised directly.
	cb := hub.Callbacks()
	data, err := cb.WorkflowStatus("wf_1")
	if err != nil || len(data) == 0 {
		t.Fatalf("WorkflowStatus = %s, %v", data, err)
	}
	if _, err := cb.WorkflowStatus("missing"); err == nil {
		t.Error("WorkflowStatus for an unknown id returned no error")
	}
	if err := cb.WorkflowCancel("wf_1"); err != nil || len(store.cancelled) != 1 {
		t.Errorf("WorkflowCancel: err=%v cancelled=%v", err, store.cancelled)
	}
}

package llamington

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestTaskHandlers(t *testing.T) {
	handlers := NewHandlers()
	ctx := context.Background()

	// Test: Start a task that will run for a while
	t.Log("=== Starting a long-running task ===")
	
	req := acp.TaskStartRequest{
		Command: "bash",
		Args:    []string{"-c", "for i in 1 2 3 4 5; do echo \"Iteration $i\"; sleep 1; done; echo \"Done!\""},
		Name:    "test task",
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal request: %v", err)
	}

	resp, err := handlers.handleTaskStart(ctx, reqBytes)
	if err != nil {
		t.Fatalf("Failed to start task: %v", err)
	}

	startResp, ok := resp.(*acp.TaskStartResponse)
	if !ok {
		t.Fatalf("Unexpected response type: %T", resp)
	}

	t.Logf("Task started with ID: %s", startResp.TaskID)

	// Give it a moment to produce some output
	time.Sleep(2 * time.Second)

	// Test: Get task logs
	t.Log("=== Getting task logs ===")
	logReq := acp.TaskLogsRequest{
		TaskID: startResp.TaskID,
	}
	logBytes, err := json.Marshal(logReq)
	if err != nil {
		t.Fatalf("Failed to marshal log request: %v", err)
	}

	logResp, err := handlers.handleTaskLogs(ctx, logBytes)
	if err != nil {
		t.Fatalf("Failed to get logs: %v", err)
	}

	logResult, ok := logResp.(*acp.TaskLogsResponse)
	if !ok {
		t.Fatalf("Unexpected log response type: %T", logResp)
	}
	t.Logf("Logs response (running: %v): %s", logResult.Running, logResult.Output)

	// Test: List tasks
	t.Log("=== Listing tasks ===")
	listResp, err := handlers.handleTaskList(ctx, nil)
	if err != nil {
		t.Fatalf("Failed to list tasks: %v", err)
	}

	t.Logf("List response: %+v", listResp)

	// Wait for task to complete
	t.Log("=== Waiting for task to complete ===")
	time.Sleep(4 * time.Second)

	// Get final logs
	logResp, err = handlers.handleTaskLogs(ctx, logBytes)
	if err != nil {
		t.Fatalf("Failed to get final logs: %v", err)
	}

	logResult, ok = logResp.(*acp.TaskLogsResponse)
	if !ok {
		t.Fatalf("Unexpected log response type: %T", logResp)
	}
	t.Logf("Final logs (running: %v, exitCode: %v): %s", logResult.Running, logResult.ExitCode, logResult.Output)

	// Release the task
	t.Log("=== Releasing task ===")
	releaseReq := acp.TaskReleaseRequest{
		TaskID: startResp.TaskID,
	}
	releaseBytes, err := json.Marshal(releaseReq)
	if err != nil {
		t.Fatalf("Failed to marshal release request: %v", err)
	}

	_, err = handlers.handleTaskRelease(ctx, releaseBytes)
	if err != nil {
		t.Fatalf("Failed to release task: %v", err)
	}

	t.Log("=== Test completed! ===")
}

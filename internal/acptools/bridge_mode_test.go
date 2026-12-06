// Smoke test: bridge mode end-to-end through a real ollama-acp-tools
// subprocess speaking MCP over stdio, proxied to a fake bridge listener.
package acptools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestBridgeModeEndToEnd(t *testing.T) {
	// Fake bridge: one tool named "ping" that echoes its "msg" arg.
	ln, sock, err := sessiontools.Listen(
		func(sessionID string) ([]sessiontools.ToolSpec, error) {
			if sessionID != "test-sess" {
				t.Errorf("list: session %q", sessionID)
			}
			return []sessiontools.ToolSpec{{
				Name:        "ping",
				Description: "Echo the msg argument",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
			}}, nil
		},
		func(sessionID, name string, args map[string]any) (string, error) {
			if name != "ping" {
				return "", os.ErrNotExist
			}
			msg, _ := args["msg"].(string)
			return "echo:" + msg, nil
		},
	)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ln.Serve(ctx)

	// Build the binary, then spawn it in bridge mode as an MCP stdio server.
	bin := t.TempDir() + "/ollama-acp-tools-test"
	build := exec.Command("go", "build", "-o", bin, "../../cmd/ollama-acp-tools")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
	defer ccancel()
	cli, err := mcpclient.NewStdioMCPClient(bin, []string{
		sessiontools.SocketEnvVar + "=" + sock,
		sessiontools.SessionEnvVar + "=test-sess",
	})
	if err != nil {
		t.Fatalf("mcp client: %v", err)
	}
	defer cli.Close()

	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
	if _, err := cli.Initialize(cctx, initReq); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	tools, err := cli.ListTools(cctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "ping" {
		t.Fatalf("expected [ping], got %+v", tools.Tools)
	}

	callReq := mcp.CallToolRequest{}
	callReq.Params.Name = "ping"
	callReq.Params.Arguments = map[string]any{"msg": "hello"}
	res, err := cli.CallTool(cctx, callReq)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("call errored: %+v", res.Content)
	}
	text, ok := res.Content[0].(mcp.TextContent)
	if !ok || text.Text != "echo:hello" {
		t.Errorf("result: %+v", res.Content[0])
	}
}

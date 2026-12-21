package cli

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

type stackArg struct {
	Stack string `json:"stack" jsonschema:"the stack as HOST/STACK, both as list_stacks names them"`
}

type planArgs struct {
	stackArg
	Files map[string]string `json:"files,omitempty" jsonschema:"files to plan with, by path in the stack; files left out stay as they are on the host; omit to plan the files already there"`
}

type proposeArgs struct {
	stackArg
	Files map[string]string `json:"files" jsonschema:"new contents of the files to change, by path in the stack; leave out unchanged files and any file holding __warpdock_hidden__"`
}

type logsArgs struct {
	stackArg
	Container string `json:"container" jsonschema:"the container's name or ID, from list_stacks"`
	Tail      int    `json:"tail,omitempty" jsonschema:"how many lines from the end, 1 to 500 (default 100)"`
}

func serveMCP(ctx context.Context, c *client) error {
	return newMCP(c).Run(ctx, &mcp.StdioTransport{})
}

// newMCP has no deploy tool, whatever the key can do: a person approves in the panel.
func newMCP(c *client) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "warpdock", Version: proto.Version}, nil)
	// answer is the API's JSON as it came; a failure reaches the model as the tool's error.
	answer := func(ctx context.Context, method, ref, rest string, in any) (*mcp.CallToolResult, any, error) {
		at, err := c.stackPath(ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		var out json.RawMessage
		if err := c.call(ctx, method, at+rest, in, &out); err != nil {
			return nil, nil, err
		}
		return text(out), nil, nil
	}

	mcp.AddTool(s, &mcp.Tool{Name: "list_stacks", Description: "List the Docker hosts, their Compose stacks and containers."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			var out json.RawMessage
			if err := c.call(ctx, "GET", "stacks", nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "read_files", Description: "Read a stack's compose file and other files. Secret values are replaced with __warpdock_hidden__."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a stackArg) (*mcp.CallToolResult, any, error) {
			return answer(ctx, "GET", a.Stack, "/files", nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "plan", Description: "Show what deploying these files would change, and whether the host's policy refuses them. Changes nothing."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a planArgs) (*mcp.CallToolResult, any, error) {
			if err := unmarked(a.Files); err != nil {
				return nil, nil, err
			}
			return answer(ctx, "POST", a.Stack, "/plan", body{Files: a.Files})
		})
	mcp.AddTool(s, &mcp.Tool{Name: "propose", Description: "Propose new file contents for a stack. Nothing is deployed: a person reviews the proposal in the Warpdock panel and approves or rejects it. Env and secret files cannot be proposed."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a proposeArgs) (*mcp.CallToolResult, any, error) {
			if err := unmarked(a.Files); err != nil {
				return nil, nil, err
			}
			return answer(ctx, "POST", a.Stack, "/proposals", body{Files: a.Files})
		})
	mcp.AddTool(s, &mcp.Tool{Name: "history", Description: "List a stack's past deploys, newest first, with their outcomes."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a stackArg) (*mcp.CallToolResult, any, error) {
			return answer(ctx, "GET", a.Stack, "/history", nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "backup_status", Description: "Whether a stack is backed up: its health, last backup, last off-site copy and last restore drill."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a stackArg) (*mcp.CallToolResult, any, error) {
			return answer(ctx, "GET", a.Stack, "/backups", nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "logs", Description: "Read the last lines of one container's log."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a logsArgs) (*mcp.CallToolResult, any, error) {
			if a.Tail == 0 {
				a.Tail = 100
			}
			return answer(ctx, "GET", a.Stack, "/logs?"+logQuery(a.Container, a.Tail), nil)
		})
	return s
}

func text(b []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

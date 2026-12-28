package localbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/official"
)

// closedWords is what an agent reads while Semper is closed: its own work
// goes on.
const closedWords = "Semper is not running on this computer, so it did not get this. Go on with your work, and tell the person when you are done that Semper was closed."

// ServeMCP is Semper's connector over in and out, for an agent on this
// computer (DECISIONS 353). It lists the tools itself, so an agent starts
// the same while Semper is closed, and hands each call to the running
// Semper. With a name, every call is that bot's.
//
// Most agents start one of these for each conversation. So a call that names
// no chat belongs to the chat of the last check-in here.
func (c *Client) ServeMCP(ctx context.Context, name, version string, in io.ReadCloser, out io.WriteCloser) error {
	srv := mcp.NewServer(&mcp.Implementation{Name: "semper", Title: "Semper", Version: version}, &mcp.ServerOptions{
		Instructions: official.LocalInstructions(name), Capabilities: &mcp.ServerCapabilities{}})
	var mu sync.Mutex
	last := "" // the chat of the last check-in
	for _, t := range official.LocalTools(name != "") {
		srv.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{}
			if len(req.Params.Arguments) > 0 {
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
					return refused("The arguments are not a JSON object."), nil
				}
				if args == nil { // null is none
					args = map[string]any{}
				}
			}
			if name != "" {
				args["agent"] = name
			}
			if s, _ := args["chat"].(string); s == "" && t.Name != "semper_checkin" {
				mu.Lock()
				if last != "" {
					args["chat"] = last
				}
				mu.Unlock()
			}
			res, err := c.Call(ctx, t.Name, args)
			var no Refused
			switch {
			case errors.Is(err, ErrClosed):
				return refused(closedWords), nil
			case errors.As(err, &no):
				return refused(string(no)), nil
			case err != nil:
				return refused("Semper could not take this: " + err.Error()), nil
			}
			if t.Name == "semper_checkin" {
				var got struct {
					Chat string `json:"chat"`
				}
				if json.Unmarshal(res.Data, &got) == nil {
					mu.Lock()
					last = got.Chat
					mu.Unlock()
				}
			}
			r := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Text}}}
			if len(res.Data) > 0 {
				r.StructuredContent = res.Data
			}
			return r, nil
		})
	}
	err := srv.Run(ctx, &mcp.IOTransport{Reader: in, Writer: out})
	if err == nil || ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, mcp.ErrConnectionClosed) {
		return nil
	}
	return err
}

func refused(words string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: words}}}
}

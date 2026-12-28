package standin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Session calls Semper's MCP tools at endpoint, as one MCP client with this
// name. A
// session that broke (Semper started again) is made again once.
func Session(name, endpoint string, tr http.RoundTripper) Call {
	var s *mcp.ClientSession
	connect := func(ctx context.Context) error {
		cl := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil)
		var err error
		s, err = cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint,
			HTTPClient: &http.Client{Transport: tr, Timeout: 3 * time.Minute}, MaxRetries: -1}, nil)
		return err
	}
	return func(ctx context.Context, tool string, args map[string]any) (map[string]any, error) {
		var last error
		for range 2 {
			if s == nil {
				if err := connect(ctx); err != nil {
					return nil, fmt.Errorf("reach %s: %w", tool, err)
				}
			}
			res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
			if err != nil {
				last = err
				_ = s.Close()
				s = nil
				continue
			}
			if res.IsError {
				var words []string
				for _, c := range res.Content {
					if t, ok := c.(*mcp.TextContent); ok {
						words = append(words, t.Text)
					}
				}
				return nil, fmt.Errorf("%s: %s", tool, strings.Join(words, " "))
			}
			out := map[string]any{}
			if res.StructuredContent != nil {
				b, err := json.Marshal(res.StructuredContent)
				if err != nil {
					return nil, err
				}
				if err := json.Unmarshal(b, &out); err != nil {
					return nil, err
				}
			}
			return out, nil
		}
		return nil, fmt.Errorf("%s: %w", tool, last)
	}
}

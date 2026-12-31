package official

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/quietlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// Calls Semper refused, in the connection log (DECISIONS 298). A call that
// went through is an input, in the agent's thread; one that did not leaves
// nothing there, so the person reads why in the platform's setup sheet:
// a path no platform has, a platform that is off, a token Semper does not
// take, or a tool's arguments it cannot keep. Only Semper's own words, the
// tool's name and an agent's name Semper keeps are written: never a token,
// and never the agent's own text.

// TokenWhy says why a token was refused on platform p's path, in the
// connection log's terms (connlog.Why...), and for a token of another
// platform, which one. oauth.Server is one.
type TokenWhy interface {
	Why(ctx context.Context, token string, p provider.ID) (string, provider.ID)
}

// toolNames are the tools a call may name, in the order they are listed.
var toolNames = []string{"semper_checkin", "semper_report", "semper_ask", "semper_ask_approval", "semper_answers", "semper_suggest", takeBackTool}

// takeBackTool is only for the person's own programs (DECISIONS 359).
const takeBackTool = "semper_take_back"

// toolsFor are the tools a platform's agents have.
func toolsFor(w platformWords) []string {
	if w.ends {
		return toolNames
	}
	return slices.DeleteFunc(slices.Clone(toolNames), func(n string) bool { return n == takeBackTool })
}

// pathRe is a path short and plain enough to repeat in the log.
var pathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,63}$`)

// unknownPathWords say a call came to a path no platform has. A path that
// looks like a connector address is named, so a wrong one is easy to spot.
func unknownPathWords(path string) string {
	if pathRe.MatchString(path) && (path == "/" || strings.HasPrefix(path, connector.MCPPath)) {
		return fmt.Sprintf("Refused a call to %s: no platform has that path. Each platform's address ends in %s.", path, addressEnds())
	}
	return "Refused a call to a path Semper does not serve."
}

// addressEnds lists how each platform's address ends: "/mcp/duet, ... or /mcp/other".
func addressEnds() string {
	var ends []string
	for _, p := range connector.OAuthPlatforms() {
		ends = append(ends, p.Path())
	}
	return strings.Join(ends[:len(ends)-1], ", ") + " or " + ends[len(ends)-1]
}

// tokenWords say why a call's token was refused.
func tokenWords(p connector.Platform, why string, other provider.ID) string {
	who := p.Who()
	again := " " + capital(who) + " must connect again, and you Allow it in Semper."
	switch why {
	case connlog.WhyNoToken:
		return "Refused a call with no connection. " + capital(who) + " does this when it starts to connect: you then Allow it in Semper."
	case connlog.WhyExpiredToken:
		return "Refused a call with a token past its hour. " + capital(who) + " normally gets a new one by itself."
	case connlog.WhyRevoked:
		return "Refused a call from a revoked connection." + again
	case connlog.WhyOtherPlatform:
		name := string(other)
		if op, ok := connector.ByID(other); ok {
			name = op.Name
		}
		return fmt.Sprintf("Refused a call to %s with a token Semper made for %s. Give %s its own address, ending in %s.", p.Path(), name, p.Name, p.Path())
	case connlog.WhyNotSaved:
		return "Semper could not read its connections, so it refused a call. If this keeps happening, restart Semper."
	}
	return "Refused a call with a token Semper does not know: from a revoked connection, or one that expired long ago." + again
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// refusedAtDoor writes a call the door refused before any tool: only for
// the platforms that sign in with OAuth, and for paths no platform has.
func (s *Server) refusedAtDoor(p connector.Platform, known bool, why string, words string) {
	if known && p.Auth != connector.AuthOAuth {
		return
	}
	e := connlog.Entry{Kind: connlog.KindRefused, Outcome: why, Words: words}
	if known {
		e.Provider = p.ID
	}
	s.opt.Log.Note(e)
}

// tokenRefused writes why a call's token was refused.
func (s *Server) tokenRefused(ctx context.Context, p connector.Platform, token string) {
	why, other := connlog.WhyUnknownToken, provider.ID("")
	if tw, ok := s.opt.Tokens.(TokenWhy); ok {
		why, other = tw.Why(ctx, token, p.ID)
	}
	if why == "" { // live again between the two reads
		return
	}
	s.refusedAtDoor(p, true, why, tokenWords(p, why, other))
}

// refusal is a tool's error with why it refused, for the log. Its text is
// the error's: what the agent reads.
type refusal struct {
	why string
	err error
}

func (r refusal) Error() string { return r.err.Error() }
func (r refusal) Unwrap() error { return r.err }

func refuseFor(why string, err error) error { return refusal{why, err} }

// ranKey marks that a tool's own handler ran: the handler's wrapper writes
// its refusal, and the middleware writes only the ones the SDK made before.
type ranKey struct{}

// grantHeader carries a call's connection from the door to the tools. The door
// always writes it, over anything a caller sent.
const grantHeader = "Semper-Connection"

// grantKey is the context key of a call's connection.
type grantKey struct{}

// agentArg is a tool input's agent argument.
type agentArg interface{ agentName() string }

func (in checkinIn) agentName() string  { return in.Agent }
func (in reportIn) agentName() string   { return in.Agent }
func (in askIn) agentName() string      { return in.Agent }
func (in approvalIn) agentName() string { return in.Agent }
func (in answersIn) agentName() string  { return in.Agent }
func (in suggestIn) agentName() string  { return in.Agent }
func (in takeBackIn) agentName() string { return in.Agent }

// logged wraps a tool's handler: a refusal is written to the log.
func logged[In agentArg, Out any](t *tools, name string, h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		if ran, ok := ctx.Value(ranKey{}).(*bool); ok {
			*ran = true
		}
		if name := in.agentName(); !t.local.mayCall(name) {
			var none Out
			return nil, none, provider.Words(fmt.Sprintf("%s called Semper too often in the last minute. Wait a little, then go on", quietlog.Clip(name, 48)))
		}
		if x := req.GetExtra(); x != nil {
			ctx = context.WithValue(ctx, grantKey{}, x.Header.Get(grantHeader))
			ctx = context.WithValue(ctx, noWordsKey{}, t.local != nil && x.Header.Get(NoWordsHeader) != "")
		}
		res, out, err := h(ctx, req, in)
		if err != nil {
			why := connlog.WhyArguments
			var r refusal
			if errors.As(err, &r) {
				why = r.why
			}
			t.refused(name, in.agentName(), why, err.Error())
		}
		return res, out, err
	}
}

// refused writes one refused tool call.
func (t *tools) refused(tool, rawAgent, why, text string) {
	if t.p.Auth != connector.AuthOAuth {
		return // Grok Bot's official mode has its own sheet, and no log
	}
	agent, err := normalize.AgentKey(rawAgent)
	if err != nil {
		agent = ""
	}
	from := ""
	if agent != "" {
		from = " from " + agent
	}
	text = strings.TrimSpace(text)
	if text != "" && !strings.HasSuffix(text, ".") {
		text += "."
	}
	t.s.opt.Log.Note(connlog.Entry{Provider: t.p.ID, Kind: connlog.KindRefused, Outcome: why, Agent: agent, Tool: tool,
		Words: fmt.Sprintf("Refused %s%s: %s", tool, from, text)})
}

// refusals is the MCP middleware for the refusals a tool's handler never
// saw: arguments that do not match the tool's schema, or a tool Semper does
// not have.
func (t *tools) refusals(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/call" || t.p.Auth != connector.AuthOAuth {
			return next(ctx, method, req)
		}
		ran := new(bool)
		res, err := next(context.WithValue(ctx, ranKey{}, ran), method, req)
		if *ran {
			return res, err
		}
		r, _ := res.(*mcp.CallToolResult)
		if err == nil && (r == nil || !r.IsError) {
			return res, err
		}
		tool, agent := "a tool", ""
		if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
			if slices.Contains(toolNames, params.Name) {
				tool = params.Name
			}
			var a struct {
				Agent string `json:"agent"`
			}
			if json.Unmarshal(params.Arguments, &a) == nil {
				agent = a.Agent
			}
		}
		text := "its arguments did not match the tool, so Semper kept nothing"
		if tool == "a tool" {
			text = "Semper has no tool by that name"
		}
		t.refused(tool, agent, connlog.WhyArguments, text)
		return res, err
	}
}

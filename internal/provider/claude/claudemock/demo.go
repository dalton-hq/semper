package claudemock

import "time"

// The demo's agents.
const (
	DemoRelease = "agent_01demorelease"
	DemoSupport = "agent_01demosupport"
)

// DemoSuggests is an agent's answer to Suggest tasks.
const DemoSuggests = "From what I have been doing:\n" +
	"- Suggested: Turn the weekly digest back on - It has been paused since Monday.\n" +
	"- Suggested: Follow up on order #1234 - It should have arrived by now.\n\n" +
	"```semper-receipt\n{\"v\":1,\"status\":\"ok\",\"summary\":\"Suggested 2 tasks\",\"duty\":null,\"artifacts\":[],\"needs\":null}\n```"

// Demo seeds two agents: builder, with a nightly scheduled deployment that
// ran at 02:00 (the night before, Claude skipped it: too many sessions at
// once), and support, with a weekly digest someone paused, that answered a
// question this morning. Send builder something about a build to see a tool
// call wait for your approval; ask either agent to research something to
// keep it working for 10 minutes and try Stop; open builder's Details to
// run, pause or resume the nightly build.
func Demo(s *Server, now time.Time) {
	s.AddEnvironment("env_01demo")
	s.AddAgent(DemoRelease, "builder", "Builds the site every night and posts a summary.")
	s.AddAgent(DemoSupport, "support", "Answers order questions from the support inbox.")
	s.AddDeployment("depl_01demonightly", DemoRelease, "Nightly build", "0 2 * * *", "UTC", false)
	s.AddDeployment("depl_01demodigest", DemoSupport, "Weekly digest", "0 9 * * 1", "Europe/London", true)
	s.AddDeploymentRun("depl_01demonightly", "", "schedule", now.Add(-31*time.Hour), "session_rate_limited_error", "too many sessions")

	at := func(ago time.Duration) string { return now.Add(-ago).UTC().Format(time.RFC3339Nano) }
	text := func(t string) []any { return []any{map[string]any{"type": "text", "text": t}} }

	night := s.AddSession("sesn_01demonight", DemoRelease, "Nightly build", "depl_01demonightly")
	night.CreatedAt = now.Add(-7 * time.Hour)
	s.AddDeploymentRun("depl_01demonightly", night.ID, "schedule", now.Add(-7*time.Hour), "", "")
	s.AddEvent(night.ID, map[string]any{"type": "user.message", "content": text("Run the nightly build and post a summary."), "processed_at": at(7 * time.Hour)})
	// Its work folds into one line under the run: three tool calls and the
	// tokens two model requests reported (DECISIONS 215, 217).
	read := s.AddEvent(night.ID, map[string]any{"type": "agent.tool_use", "name": "read", "input": map[string]any{"file_path": "package.json"},
		"evaluated_permission": "allow", "evaluation": map[string]any{"type": "always_allow"}, "processed_at": at(7*time.Hour - 8*time.Second)})
	s.AddEvent(night.ID, map[string]any{"type": "agent.tool_result", "tool_use_id": read, "content": text("{\"name\": \"site\"}"), "is_error": false,
		"processed_at": at(7*time.Hour - 9*time.Second)})
	s.AddEvent(night.ID, map[string]any{"type": "span.model_request_end", "processed_at": at(7*time.Hour - 15*time.Second),
		"model_usage": map[string]any{"input_tokens": 8200, "output_tokens": 310, "cache_read_input_tokens": 4096, "cache_creation_input_tokens": 0}})
	use := s.AddEvent(night.ID, map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "npm ci && npm run build"},
		"evaluated_permission": "allow", "evaluation": map[string]any{"type": "always_allow"}, "processed_at": at(7*time.Hour - 20*time.Second)})
	s.AddEvent(night.ID, map[string]any{"type": "agent.tool_result", "tool_use_id": use, "content": text("built in 41s"), "is_error": false,
		"processed_at": at(7*time.Hour - 61*time.Second)})
	log := s.AddEvent(night.ID, map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "git log --oneline -3"},
		"evaluated_permission": "allow", "evaluation": map[string]any{"type": "always_allow"}, "processed_at": at(7*time.Hour - 64*time.Second)})
	s.AddEvent(night.ID, map[string]any{"type": "agent.tool_result", "tool_use_id": log, "content": text("3 commits"), "is_error": false,
		"processed_at": at(7*time.Hour - 65*time.Second)})
	s.AddEvent(night.ID, map[string]any{"type": "span.model_request_end", "processed_at": at(7*time.Hour - 89*time.Second),
		"model_usage": map[string]any{"input_tokens": 9400, "output_tokens": 520, "cache_read_input_tokens": 8192, "cache_creation_input_tokens": 0}})
	s.AddEvent(night.ID, map[string]any{"type": "agent.message", "processed_at": at(7*time.Hour - 90*time.Second), "content": text(
		"Nightly build passed in 41 s. Three commits since yesterday, all green.\n\n" +
			"```semper-receipt\n{\"v\":1,\"status\":\"ok\",\"summary\":\"Nightly build passed\",\"duty\":null,\"artifacts\":[],\"needs\":null}\n```")})
	s.AddEvent(night.ID, map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": "end_turn"}, "processed_at": at(7*time.Hour - 91*time.Second)})

	inbox := s.AddSession("sesn_01demoinbox", DemoSupport, "Order #1234 inquiry", "")
	inbox.CreatedAt = now.Add(-50 * time.Minute)
	s.AddEvent(inbox.ID, map[string]any{"type": "user.message", "content": text("Where is order #1234?"), "processed_at": at(50 * time.Minute)})
	s.AddEvent(inbox.ID, map[string]any{"type": "agent.message", "processed_at": at(49 * time.Minute), "content": text(
		"It shipped yesterday and arrives Tuesday. Tracking: https://track.example.com/1234")})
}

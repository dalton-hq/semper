package claudemock

import "fmt"

// Start begins a session of an agent from outside Semper, as another client
// of the API does (a script, a teammate in the Console), for the local lab's
// showcase (make lab-show): text is its first message, and the agent
// answers it as it answers any other. It returns the session's id.
func (s *Server) Start(agentID, title, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	env := "env_mock"
	if len(s.envs) > 0 {
		env = s.envs[0]
	}
	se := s.addSession(fmt.Sprintf("sesn_%06d", s.nextID), agentID, title, env, "", nil)
	s.userMessage(se, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	return se.ID
}

// Waiting is how many of an agent's sessions wait for a tool confirmation.
func (s *Server) Waiting(agentID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, se := range s.sessions {
		if se.AgentID == agentID && se.askID != "" {
			n++
		}
	}
	return n
}

// Working is how many of an agent's sessions run now.
func (s *Server) Working(agentID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, se := range s.sessions {
		if se.AgentID == agentID && (se.Status == "running" || se.Status == "rescheduling") {
			n++
		}
	}
	return n
}

package routinesmock

// The demo's routines, with tokens that are not secrets.
var DemoRoutines = []struct{ ID, Name, Token string }{
	{"trig_01demoreview", "Nightly PR review", "sk-ant-oat01-mock-review-not-a-secret"},
	{"trig_01demotriage", "Alert triage", "sk-ant-oat01-mock-triage-not-a-secret"},
}

// Demo adds the demo's routines.
func Demo(s *Server) {
	for _, r := range DemoRoutines {
		s.AddRoutine(r.ID, r.Token)
	}
}

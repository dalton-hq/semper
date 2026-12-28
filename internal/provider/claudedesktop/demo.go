package claudedesktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WriteDemo makes a fake Claude folder in dir for `semper serve --provider
// mock --scenario claude`: two local tasks, the sessions two runs made this
// morning and yesterday, and a session of the person's own that is no task's
// run. It never writes anywhere else; the demo's dir is thrown away.
func WriteDemo(dir string, now time.Time) error {
	write := func(rel, content string, mod time.Time) error {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			return err
		}
		return os.Chtimes(p, mod, mod)
	}
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	review := "Look at every pull request merged since yesterday and list the ones that need a second look, with one line each on why."
	tasks := map[string]string{
		"daily-review": "---\nname: daily-review\ndescription: Review yesterday's merged pull requests\n---\n\n" + review + "\n",
		"dependency-audit": "---\nname: dependency-audit\ndescription: Check dependencies for known issues every Monday\n---\n\n" +
			"Run npm audit and summarize anything high or critical.\n",
	}
	for name, body := range tasks {
		if err := write("scheduled-tasks/"+name+"/SKILL.md", body, now.Add(-72*time.Hour)); err != nil {
			return err
		}
	}
	session := func(id string, at time.Time, first, answer string) error {
		ls := []string{
			fmt.Sprintf(`{"type":"user","uuid":"%s-1","sessionId":"%s","timestamp":"%s","message":{"role":"user","content":%q}}`, id, id, ts(at), first),
			fmt.Sprintf(`{"type":"assistant","uuid":"%s-2","sessionId":"%s","timestamp":"%s","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-%s","name":"Bash","input":{}}]}}`, id, id, ts(at.Add(20*time.Second)), id),
			fmt.Sprintf(`{"type":"assistant","uuid":"%s-3","sessionId":"%s","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, id, id, ts(at.Add(2*time.Minute)), answer),
		}
		return write("projects/-Users-demo-shop/"+id+".jsonl", strings.Join(ls, "\n")+"\n", at.Add(2*time.Minute))
	}
	morning := now.Add(-3 * time.Hour)
	if err := session("demo-review-today", morning, review, "Two of the five merged pull requests need a look: #412 changes the checkout tax rounding without a test, and #415 turns off a lint rule for the whole repo."); err != nil {
		return err
	}
	if err := session("demo-review-yesterday", morning.Add(-24*time.Hour), review, "All three merged pull requests look fine."); err != nil {
		return err
	}
	return session("demo-mine", now.Add(-time.Hour), "Help me rename the cart helper.", "Renamed it in four files.")
}

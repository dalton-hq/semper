package claudedesktop

import (
	"strings"
)

// skill is what a task's SKILL.md says (Docs: "YAML frontmatter for name and
// description, with the prompt as the body").
type skill struct {
	Name, Description, Prompt string
}

// parseSkill reads the frontmatter's name and description and the body. It
// understands plain, quoted and folded (> or |) values, which is all a task
// file needs, and never fails: a file without a closed frontmatter is all
// prompt. Semper does not take a YAML library for two keys (DECISIONS 087).
func parseSkill(data []byte) skill {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return skill{Prompt: strings.TrimSpace(text)}
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return skill{Prompt: strings.TrimSpace(text)}
	}
	s := skill{Prompt: strings.TrimSpace(strings.Join(lines[end+1:], "\n"))}
	front := lines[1:end]
	for i := 0; i < len(front); i++ {
		line := front[i]
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == ">" || value == "|" || value == ">-" || value == "|-" {
			var parts []string
			for i+1 < len(front) && (strings.HasPrefix(front[i+1], " ") || strings.HasPrefix(front[i+1], "\t")) {
				i++
				parts = append(parts, strings.TrimSpace(front[i]))
			}
			sep := " "
			if value[0] == '|' {
				sep = "\n"
			}
			value = strings.Join(parts, sep)
		} else if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		switch strings.TrimSpace(key) {
		case "name":
			s.Name = value
		case "description":
			s.Description = value
		}
	}
	return s
}

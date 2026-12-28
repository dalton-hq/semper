package localbot

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dalton-hq/semper/internal/secrets"
)

// What a command is called in Semper, from its own words. Those can hold a
// password (`env DB_PASSWORD=… ./backup.sh`, `bash -c "PGPASSWORD=… pg_dump"`),
// so only the name of a program or of a file is ever taken, and nothing at all
// when that is not plain to see: the bot's own name serves then.

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "cmd": true, "powershell": true, "pwsh": true}

// scripted are the languages whose program is the file they run.
var scripted = map[string]bool{"python": true, "node": true, "bun": true, "deno": true, "ruby": true, "perl": true, "php": true}

var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	plainName  = regexp.MustCompile(`^\.?[\pL\pN][\pL\pN._@+-]{0,79}$`)
	// These take no word after them and hold no program.
	shellFlags  = regexp.MustCompile(`^([-+][eufxvlih]+|--(login|norc|noprofile|posix))$`)
	quietFlags  = regexp.MustCompile(`^(-[wvlf]+|--[a-z][a-z-]*=.*|--(watch|test|inspect))$`)
	quietPython = regexp.MustCompile(`^-[uBEsSIOqxv]+$`)
	codeFlags   = regexp.MustCompile(`^--(eval|print|exec|command)\b`)
)

// commandName is what a command is called: backup for ./backup.sh. "" when it
// has no name of its own.
func commandName(command []string) string {
	if len(command) == 0 {
		return ""
	}
	// A path has slashes, and so may anything else: take a file's name only
	// from words that are one.
	name := filepath.Base(filepath.ToSlash(command[0]))
	switch program := strings.TrimSuffix(strings.TrimRight(name, "0123456789."), ".exe"); {
	case program == "env":
		return commandName(afterEnv(command[1:]))
	case shells[program] || scripted[program]:
		name = fileRun(command[1:], program)
	}
	if ext := filepath.Ext(name); ext != "" && ext != name {
		name = name[:len(name)-len(ext)]
	}
	if strings.ContainsAny(command[0], "=\"'$;|&") || !plainName.MatchString(name) || secrets.LooksLikeCredential(name, nil) {
		return ""
	}
	return name
}

// afterEnv is the command that env runs: after its flags and its settings.
func afterEnv(words []string) []string {
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "-u" || w == "--unset" || w == "-C" || w == "--chdir":
			i++
		case w == "-S" || strings.HasPrefix(w, "--split-string"):
			return nil // a whole command in one word
		case strings.HasPrefix(w, "-") || assignment.MatchString(w):
		default:
			return words[i:]
		}
	}
	return nil
}

// fileRun is the file a shell or a language runs: python3 -u backup.py is
// backup.py. "" for a program given in its words, or a flag not known here.
func fileRun(words []string, program string) string {
	shell := shells[program]
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == "-m" && !shell && i+1 < len(words): // python3 -m backup
			return strings.ReplaceAll(words[i+1], ".", "-")
		case w == "run" && !shell: // bun run, deno run
		case shell && shellFlags.MatchString(w):
		case shell && strings.EqualFold(w, "-File"): // powershell
		case shell && (w == "-o" || w == "+o" || w == "-O"): // an option, by its name
			i++
		case codeFlags.MatchString(w):
			return ""
		case !shell && quietFlags.MatchString(w), program == "python" && quietPython.MatchString(w):
		case strings.HasPrefix(w, "-") || strings.HasPrefix(w, "/") && len(w) == 2:
			return ""
		case strings.ContainsAny(w, "=\"'$;|&"):
			return ""
		default:
			return filepath.Base(filepath.ToSlash(w))
		}
	}
	return ""
}

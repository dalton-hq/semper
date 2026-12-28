package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The names Semper gives its files and settings. tools/rename rewrites them with
// the rest of the code when the product is renamed (DECISIONS 070).
const (
	// Name is the product's name, for messages about the names themselves.
	Name = "Semper"
	// EnvPrefix starts every environment variable Semper reads, such as SEMPER_HOME.
	EnvPrefix = "SEMPER_"
	// KeychainService is where Semper keeps its own secrets in the OS keychain.
	KeychainService = "semper"
)

// Names are a product's name and what its home and files are called.
type Names struct {
	Product string // Semper
	Home    string // the folder in the user's home: .semper
	DB      string // the database in the home: semper.db
	Socket  string // the control socket in the home: semper.sock
}

// Current is what the home and its files are called now.
var Current = Names{Product: Name, Home: ".semper", DB: "semper.db", Socket: "semper.sock"}

// Former names, newest first, so data from before a rename is found. Each line
// is marked rename:keep, so tools/rename leaves it as it is. A former name
// equal to the current one, as before the sweep that retires it, is skipped.
var (
	Former = []Names{
		{Product: "Orus", Home: ".orus", DB: "orus.db", Socket: "orus.sock"}, // rename:keep (DECISIONS 043 to 061)
		{Product: "Oru", Home: ".oru", DB: "oru.db", Socket: "oru.sock"},     // rename:keep (DECISIONS 017 to 043)
	}
	// FormerEnvPrefixes start the environment variables of a former name. Oru's
	// were dropped at 043, so ORU_ALLOW_SEND left in a shell stays ignored.
	FormerEnvPrefixes = []string{"ORUS_"} // rename:keep
	// FormerKeychainServices held Semper's secrets under a former name.
	FormerKeychainServices = []string{"orus"} // rename:keep
)

// Moved is one folder or file MoveFormer moved.
type Moved struct{ From, To string }

// ErrFormerRunning means a daemon from before a rename still runs on the data
// that would move.
var ErrFormerRunning = errors.New("a daemon from before the rename is still running")

// FormerRunning says which product still runs, and on which home.
type FormerRunning struct {
	Product, Home string
}

func (e *FormerRunning) Error() string {
	return fmt.Sprintf("%s still runs on %s", e.Product, e.Home)
}

func (e *FormerRunning) Is(target error) bool { return target == ErrFormerRunning }

// MoveFormer carries data from before a rename forward, once (DECISIONS 070):
//
//   - When the home is not set in the environment and the current home does
//     not exist, the newest former home that exists moves to it (Former).
//   - Then, in the home in use, when the current database does not exist, the
//     newest former database moves to it with its -wal and -shm files.
//
// It never moves over anything, and never while a daemon answers on the
// former socket next to what would move: then it returns a *FormerRunning.
// answers reports whether a daemon answers on a socket (SocketAnswers).
func MoveFormer(getenv func(string) string, userHome string, answers func(socket string) bool) ([]Moved, error) {
	return moveFormer(getenv(EnvPrefix+"HOME"), userHome, Current, Former, answers)
}

func moveFormer(setHome, userHome string, cur Names, former []Names, answers func(string) bool) ([]Moved, error) {
	var moved []Moved
	home := setHome
	if home == "" {
		if userHome == "" {
			return nil, nil
		}
		home = filepath.Join(userHome, cur.Home)
		if !exists(home) {
			for _, f := range former {
				old := filepath.Join(userHome, f.Home)
				if f.Home == cur.Home || !isDir(old) {
					continue
				}
				if answers(filepath.Join(old, f.Socket)) {
					return nil, &FormerRunning{Product: f.Product, Home: old}
				}
				if err := os.Rename(old, home); err != nil {
					return nil, fmt.Errorf("move %s to %s: %w", old, home, err)
				}
				moved = append(moved, Moved{old, home})
				break
			}
		}
	}
	if !isDir(home) {
		return moved, nil
	}
	db := filepath.Join(home, cur.DB)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if exists(db + suffix) {
			return moved, nil // never over the current database, or a stray file of its name
		}
	}
	for _, f := range former {
		old := filepath.Join(home, f.DB)
		if f.DB == cur.DB || !isFile(old) {
			continue
		}
		if answers(filepath.Join(home, f.Socket)) {
			return moved, &FormerRunning{Product: f.Product, Home: home}
		}
		// The write-ahead log first and the database last: SQLite reads a
		// database's -wal by its name, so they must never be apart under the
		// new name.
		for _, suffix := range []string{"-wal", "-shm", ""} {
			if !exists(old + suffix) {
				continue
			}
			if err := os.Rename(old+suffix, db+suffix); err != nil {
				return moved, fmt.Errorf("move %s to %s: %w", old+suffix, db+suffix, err)
			}
		}
		moved = append(moved, Moved{old, db})
		break
	}
	return moved, nil
}

// SocketAnswers reports whether a daemon answers on the Unix socket at path.
// A socket file left by a crash does not answer.
func SocketAnswers(path string) bool {
	c, err := net.DialTimeout("unix", path, 500*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// Adopted is an environment variable read under its former name.
type Adopted struct{ Old, New string }

// AdoptFormerEnv sets each variable that has a former prefix under the current
// prefix, when the variable under the current prefix is not set at all, so the
// rest of the program reads only current names. A current variable set to
// anything, even empty, wins. Nothing is set when neither is, so the dev
// guardrail (DECISIONS 016) stays closed.
func AdoptFormerEnv(environ []string, lookup func(string) (string, bool), set func(key, value string) error) ([]Adopted, error) {
	return adoptEnv(environ, lookup, set, EnvPrefix, FormerEnvPrefixes)
}

func adoptEnv(environ []string, lookup func(string) (string, bool), set func(string, string) error, current string, former []string) ([]Adopted, error) {
	var out []Adopted
	for _, prefix := range former {
		if prefix == current {
			continue
		}
		for _, kv := range environ {
			k, v, _ := strings.Cut(kv, "=")
			if !strings.HasPrefix(k, prefix) || len(k) == len(prefix) {
				continue
			}
			nk := current + k[len(prefix):]
			if _, ok := lookup(nk); ok {
				continue
			}
			if err := set(nk, v); err != nil {
				return out, fmt.Errorf("set %s from %s: %w", nk, k, err)
			}
			out = append(out, Adopted{Old: k, New: nk})
		}
	}
	return out, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

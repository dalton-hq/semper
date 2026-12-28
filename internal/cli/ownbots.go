package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
)

// ownBots is the command the app shows for the person's own bots (DECISIONS
// 353). The app keeps semper deep inside itself and it is on nobody's PATH, so
// Semper keeps a link at ~/.semper/bin/semper: a line in a crontab or in an
// agent's settings goes on working when the app moves or updates.
func ownBots(home, userHome string, executable func() (string, error), log *slog.Logger) api.OwnBots {
	o := api.OwnBots{Windows: runtime.GOOS == "windows", UserHome: userHome}
	if filepath.Clean(home) != filepath.Clean(filepath.Join(userHome, config.Current.Home)) {
		o.Home = home
	}
	exe, err := executable()
	if err != nil {
		log.Warn("semper could not tell where its own command is", "err", err)
		return o
	}
	o.Command = exe
	if o.Windows {
		return o // a link needs more rights there
	}
	link, err := linkCommand(home, exe)
	if err != nil {
		log.Warn("semper could not keep a link to its command, so the app shows the long path", "err", err)
		return o
	}
	o.Command = link
	return o
}

// linkCommand points <home>/bin/semper at exe. It never replaces a file that
// is not a link: that is somebody's.
func linkCommand(home, exe string) (string, error) {
	dir := filepath.Join(home, "bin")
	link := filepath.Join(dir, "semper")
	if filepath.Clean(exe) == link {
		return link, nil // started through the link
	}
	switch at, err := os.Lstat(link); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	case at.Mode()&fs.ModeSymlink == 0:
		return "", fmt.Errorf("%s is a file, not a link", link)
	default:
		if to, err := os.Readlink(link); err == nil && to == exe {
			return link, nil
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Made beside and moved over, so a job that starts now finds one or the other.
	next := filepath.Join(dir, fmt.Sprintf(".semper-%d", os.Getpid()))
	_ = os.Remove(next)
	if err := os.Symlink(exe, next); err != nil {
		return "", err
	}
	if err := os.Rename(next, link); err != nil {
		_ = os.Remove(next)
		return "", err
	}
	return link, nil
}

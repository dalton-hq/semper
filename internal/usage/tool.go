package usage

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Section is where a tool shows on the page.
type Section int

const (
	Platform Section = iota + 1 // an agent platform Semper reads
	Semper                      // a request Semper makes for itself
	Computer                    // this computer: the local server, the socket, the home folder
)

// Tool is what one integration declares about itself, beside the code that
// makes its calls (DECISIONS 183). Facts only, in the page's words: each line
// must stay true of the code next to it, and its tests tie the two together.
// Never a secret: a credential is named, never shown.
type Tool struct {
	ID       string // "hermes", "claude", "version-check", ...
	Name     string
	Section  Section
	Provider string // its provider id, when it is one

	Connects   string // how it connects, a sentence or two
	Hosts      []Host
	SignIn     string // where its sign-in comes from and where it is kept
	Reads      []Call
	Writes     []Call
	WritesNote string // what every write waits for
	Never      []Never

	Identity     []Header // the headers it sends, a credential in words
	IdentityNote string   // what those mean, in one plain sentence

	Inbound  []Inbound // who calls Semper for it
	Keychain []Secret
	Files    []File

	DesktopOnly bool     // only the desktop app does this
	OS          []string // the systems it happens on; empty for every one
	Note        string
}

// Host is one host a tool talks to and what goes there.
type Host struct{ Host, What string }

// Call is one read or write. Key is the method or route as the code names it,
// and what its client counts under.
type Call struct {
	Key    string
	What   string
	When   string // how often, from the code's own numbers, or what starts it
	Host   string // which of the tool's hosts, when it has several
	Off    bool   // switched off in the code: never called
	OffWhy string
	// Uncounted: no counter counts it. A read of files on this computer, or
	// a request the desktop app's Electron makes by itself.
	Uncounted bool
	// Kind is the kind of call a stop switches off with it, in the stop's
	// words ("sends", "reads"; DECISIONS 180). Empty when no stop applies.
	Kind string
}

// Never is a call the tool never makes, and why.
type Never struct{ Key, Why string }

// Header is one header a tool sends, to which of its hosts when it has
// several. A credential's value is words, never the value.
type Header struct{ Host, Name, Value string }

// Inbound is one way something calls Semper.
type Inbound struct{ Address, Who, Key string }

// Secret is one keychain item, by name.
type Secret struct {
	Service, Item, What string
}

// File is one file or folder, with ~ for the home folder.
type File struct {
	Path, What string
	Kept       bool // Semper writes it; otherwise it only reads it
}

// Keys is every call the tool declares.
func (t Tool) Keys() map[string]bool {
	out := make(map[string]bool, len(t.Reads)+len(t.Writes))
	for _, c := range t.Reads {
		out[c.Key] = true
	}
	for _, c := range t.Writes {
		out[c.Key] = true
	}
	return out
}

// Check says what is wrong with a declaration: no id, a call with no key, a
// key declared twice.
func (t Tool) Check() error {
	if t.ID == "" {
		return errors.New("a tool needs an id")
	}
	seen := map[string]bool{}
	for _, c := range append(append([]Call{}, t.Reads...), t.Writes...) {
		if c.Key == "" {
			return fmt.Errorf("%s: a call with no key", t.ID)
		}
		if seen[c.Key] {
			return fmt.Errorf("%s: %q is declared twice", t.ID, c.Key)
		}
		seen[c.Key] = true
	}
	return nil
}

// Every says how often, from a constant in the code: "every 15 s", "every 5
// min", "every minute", "once a day".
func Every(d time.Duration) string {
	switch d {
	case time.Minute:
		return "every minute"
	case time.Hour:
		return "every hour"
	case 24 * time.Hour:
		return "once a day"
	}
	return "every " + Duration(d)
}

// Duration is a short duration in words: "30 s", "5 min", "2 h".
func Duration(d time.Duration) string {
	switch {
	case d < time.Minute || d%time.Minute != 0:
		return strconv.FormatInt(int64(d/time.Second), 10) + " s"
	case d < time.Hour || d%time.Hour != 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + " min"
	}
	return strconv.FormatInt(int64(d/time.Hour), 10) + " h"
}

// Cadence is how often the poller reads, from its own constants
// (poller.UsageCadence). The daemon hands it to each declaration, so a
// provider's package never imports the poller.
type Cadence struct {
	Roster, Hot, Warm, Cold time.Duration // the tiers (ARCHITECTURE 9.1)
	Version                 time.Duration // a tool's version
	Asleep                  time.Duration // while the agents sleep, the question whether they are up
	Intent                  time.Duration // after a person acts, how long reads may wake sleeping agents
}

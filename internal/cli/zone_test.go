package cli

import (
	"errors"
	"testing"
)

// The demo seed's deadline needs the person's time zone by name: Go's
// time.Local is called "Local", which a deadline refuses. TZ wins, then
// the zone /etc/localtime points at, then UTC.
func TestThePersonsZoneHasAName(t *testing.T) {
	link := func(target string) func(string) (string, error) {
		return func(p string) (string, error) {
			if p != "/etc/localtime" {
				t.Errorf("read %q", p)
			}
			if target == "" {
				return "", errors.New("not a link")
			}
			return target, nil
		}
	}
	for _, c := range []struct {
		name, tz, target, want string
	}{
		{"TZ set", "Asia/Jerusalem", "/var/db/timezone/zoneinfo/Europe/Paris", "Asia/Jerusalem"},
		{"TZ with a colon", ":Europe/Berlin", "", "Europe/Berlin"},
		{"macOS link", "", "/var/db/timezone/zoneinfo/Europe/Paris", "Europe/Paris"},
		{"Linux link", "", "/usr/share/zoneinfo/America/New_York", "America/New_York"},
		{"no link", "", "", "UTC"},
		{"a TZ Go does not know", "Mars/Olympus", "/usr/share/zoneinfo/Europe/Rome", "Europe/Rome"},
		{"a file path in TZ", ":/etc/localtime", "/usr/share/zoneinfo/Asia/Tokyo", "Asia/Tokyo"},
		{"Local", "Local", "", "UTC"},
	} {
		t.Run(c.name, func(t *testing.T) {
			getenv := func(k string) string {
				if k == "TZ" {
					return c.tz
				}
				return ""
			}
			loc := personZone(getenv, link(c.target))
			if loc.String() != c.want {
				t.Errorf("zone = %q, want %q", loc.String(), c.want)
			}
		})
	}
}

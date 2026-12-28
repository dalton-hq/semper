package cli

import (
	"strings"
	"time"
)

// personZone is the person's time zone by its name, for the demo seed's
// deadline: time.Local is called "Local", and a deadline needs a name like
// Europe/London (duty.LoadZone). TZ comes first, then the zone
// /etc/localtime points at (macOS and most Linux), then UTC.
func personZone(getenv func(string) string, readlink func(string) (string, error)) *time.Location {
	if tz := strings.TrimPrefix(getenv("TZ"), ":"); tz != "" && tz != "Local" && !strings.HasPrefix(tz, "/") {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if target, err := readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok && name != "" {
			if loc, err := time.LoadLocation(name); err == nil {
				return loc
			}
		}
	}
	return time.UTC
}

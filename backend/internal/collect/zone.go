package collect

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// TimeZone returns the machine's IANA zone name where found, else its UTC offset, and the offset
// now in seconds east of UTC. Schedules run on this clock.
func TimeZone(now time.Time) (string, int) {
	_, offset := now.Zone()
	name := time.Local.String()
	if name == "Local" {
		// Go names the zone read from /etc/localtime "Local"; that file usually links into the
		// zoneinfo tree, whose path names the zone.
		if p, err := os.Readlink("/etc/localtime"); err == nil {
			if _, zone, ok := strings.Cut(p, "zoneinfo/"); ok && zone != "" {
				name = zone
			}
		}
	}
	if name == "Local" || name == "" {
		name = "UTC"
		if offset != 0 {
			sign, o := '+', offset
			if o < 0 {
				sign, o = '-', -o
			}
			name = fmt.Sprintf("UTC%c%02d:%02d", sign, o/3600, o%3600/60)
		}
	}
	return name, offset
}

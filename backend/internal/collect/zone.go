package collect

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func TimeZone(now time.Time) (string, int) {
	_, offset := now.Zone()
	name := time.Local.String()
	if name == "Local" {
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

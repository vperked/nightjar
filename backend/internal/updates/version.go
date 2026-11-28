package updates

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	versionRE    = regexp.MustCompile(`\d+(?:\.\d+)+`)
	prereleaseRE = regexp.MustCompile(`(?i)(alpha|beta|rc|pre|dev|nightly)`)
)

func ExtractVersion(s string) string { return versionRE.FindString(s) }

func Compare(a, b string) int {
	as, bs := strings.Split(ExtractVersion(a), "."), strings.Split(ExtractVersion(b), ".")
	for i := range max(len(as), len(bs)) {
		x, y := part(as, i), part(bs, i)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	}
	return 0
}

func part(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(parts[i])
	return n
}

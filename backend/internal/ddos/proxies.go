package ddos

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// defaultNginxDir is where nginx's settings are, when the defender is not told otherwise.
const defaultNginxDir = "/etc/nginx"

// proxiesEvery is how often nginx's settings are read again.
const proxiesEvery = 5 * time.Minute

// Limits on what is read, so a strange settings directory cannot slow the defender down.
const (
	maxNginxFiles    = 500
	maxNginxFileSize = 1 << 20
)

// proxiesLocked are the networks nginx takes visitors' addresses from, read again now and then.
func (d *Defender) proxiesLocked() []string {
	now := d.now()
	if d.proxiesRead.IsZero() || now.Sub(d.proxiesRead) >= proxiesEvery || now.Before(d.proxiesRead) {
		dir := d.NginxDir
		if dir == "" {
			dir = defaultNginxDir
		}
		d.proxies, d.proxiesRead = RealIPFrom(dir), now
	}
	return d.proxies
}

// RealIPFrom returns the addresses and networks in nginx's set_real_ip_from lines under dir ("-"
// for none). Networks wide enough to cover much of the internet (such as 0.0.0.0/0) are skipped,
// since trusting them would disable the defender.
func RealIPFrom(dir string) []string {
	if dir == "-" {
		return nil
	}
	var out []string
	files := 0
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() {
			return nil
		}
		// sites-enabled uses symlinks; Stat follows them.
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxNginxFileSize {
			return nil
		}
		if files++; files > maxNginxFiles {
			return filepath.SkipAll
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line, _, _ = strings.Cut(line, "#")
			for _, stmt := range strings.Split(line, ";") {
				f := strings.Fields(stmt)
				if len(f) == 2 && f[0] == "set_real_ip_from" && narrowEnough(f[1]) {
					out = append(out, f[1])
				}
			}
		}
		return nil
	})
	return out
}

// narrowEnough reports whether a set_real_ip_from value is an address or a network no wider than an
// IPv4 /8 or IPv6 /16.
func narrowEnough(s string) bool {
	if ip := net.ParseIP(s); ip != nil {
		return true
	}
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		return false
	}
	ones, bits := n.Mask.Size()
	return (bits == 32 && ones >= 8) || (bits == 128 && ones >= 16)
}

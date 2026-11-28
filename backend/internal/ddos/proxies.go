package ddos

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultNginxDir = "/etc/nginx"

const proxiesEvery = 5 * time.Minute

const (
	maxNginxFiles    = 500
	maxNginxFileSize = 1 << 20
)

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

package ddos

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Busy is what is running that explains heavy traffic, such as installs or a torrent client.
type Busy struct {
	// Installing names what is installing or updating ("apt-get", "Nightjar installing Sonarr").
	Installing string `json:"installing,omitempty"`
	// Torrents names a torrent client that is running; its UDP traffic is uTP, not a flood.
	Torrents string `json:"torrents,omitempty"`
}

// installers are programs whose running means packages are being downloaded and installed.
var installers = []string{"apt", "apt-get", "aptitude", "dpkg", "unattended-upgr", "yum", "dnf", "rpm", "zypper", "pacman", "apk", "flatpak", "pip", "pip3", "npm", "pnpm", "yarn", "cargo"}

// torrentClients are programs that move most of their traffic over UDP.
var torrentClients = []string{"qbittorrent-nox", "qbittorrent", "transmission-da", "deluged", "rtorrent", "aria2c"}

// ReadBusy reports what is running from /proc. Program names are the kernel's comm, cut at 15
// characters; snap and docker count only while fetching.
func ReadBusy(root string) Busy {
	var b Busy
	dirs, _ := os.ReadDir(root)
	for _, d := range dirs {
		if d.Name()[0] < '0' || d.Name()[0] > '9' {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, d.Name(), "comm"))
		if err != nil {
			continue
		}
		comm := strings.TrimSpace(string(raw))
		switch {
		case b.Installing == "" && slices.Contains(installers, comm):
			b.Installing = comm
		case b.Installing == "" && (comm == "snap" || comm == "docker"):
			args, _ := os.ReadFile(filepath.Join(root, d.Name(), "cmdline"))
			for _, a := range strings.Split(string(args), "\x00") {
				if a == "install" || a == "refresh" || a == "pull" {
					b.Installing = comm + " " + a
				}
			}
		case b.Torrents == "" && slices.Contains(torrentClients, comm):
			b.Torrents = comm
		}
	}
	return b
}

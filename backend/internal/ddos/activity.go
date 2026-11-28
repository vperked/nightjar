package ddos

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Busy struct {
	Installing string `json:"installing,omitempty"`
	Torrents   string `json:"torrents,omitempty"`
}

var installers = []string{"apt", "apt-get", "aptitude", "dpkg", "unattended-upgr", "yum", "dnf", "rpm", "zypper", "pacman", "apk", "flatpak", "pip", "pip3", "npm", "pnpm", "yarn", "cargo"}

var torrentClients = []string{"qbittorrent-nox", "qbittorrent", "transmission-da", "deluged", "rtorrent", "aria2c"}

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

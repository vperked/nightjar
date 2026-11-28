package systemd

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func SystemState() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", "is-system-running").Output()
	return strings.TrimSpace(string(out))
}

func Settling(state string) bool {
	switch state {
	case "initializing", "starting", "stopping":
		return true
	}
	return false
}

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nightjar/internal/ddos"
	"nightjar/internal/firewall"
)

const (
	StateDir = "/var/lib/nightjar-agent"
	ExePath  = StateDir + "/nightjar-agent"
	BinPath  = "/usr/local/bin/nightjar-agent"
	EnvPath  = "/etc/nightjar-agent.env"
	UnitName = "nightjar-agent.service"
	UnitPath = "/etc/systemd/system/" + UnitName
)

func Unit() string {
	return `[Unit]
Description=Nightjar agent (reports this machine's readings to the dashboard)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=` + EnvPath + `
ExecStart=` + ExePath + `
StateDirectory=nightjar-agent
# iptables (the legacy kind) takes this lock to change rules, when defending or setting firewall rules.
ReadWritePaths=-/run/xtables.lock
# SSH logins managed from the dashboard: keys go in each account's ~/.ssh, and keys-only is a file
# of the agent's own in sshd_config.d.
ReadWritePaths=-/etc/ssh/sshd_config.d -/root -/home
Restart=always
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictRealtime=true
MemoryMax=128M

[Install]
WantedBy=multi-user.target
`
}

const envHeader = "# Read by nightjar-agent.service. The token must match the one saved in the dashboard."

func Env(listen, token string, plain bool, firewall string) string {
	return Settings{Listen: listen, Token: token, Plain: plain, Firewall: firewall}.Env()
}

type Settings struct {
	Listen, Token string
	Plain         bool
	Firewall      string
	FirewallSet   bool
	NoSmart       bool
	Other         []string
}

const FirewallOff = "off"

const FirewallNone = "none"

func (s Settings) Env() string {
	env := envHeader + "\nAGENT_LISTEN=" + s.Listen + "\nAGENT_TOKEN=" + s.Token + "\nAGENT_TLS=" + strconv.FormatBool(!s.Plain) + "\n"
	if s.Firewall != "" {
		env += "AGENT_FIREWALL=" + s.Firewall + "\n"
	}
	if s.NoSmart {
		env += "AGENT_SMART=off\n"
	}
	for _, line := range s.Other {
		env += line + "\n"
	}
	return env
}

type Options struct {
	Firewall  bool
	Smart     bool
	LeavePort bool
	AskedTLS  bool
}

var ErrPlainToken = errors.New("this agent served plain HTTP, so its token has crossed the network unencrypted; over HTTPS the token is also its key. Make a new token in the dashboard (the server's Connection settings) and run install again with -token")

func CheckMoveToHTTPS(saved Settings, installed bool, token string, plain bool, opt Options) error {
	if !installed || !saved.Plain || plain {
		return nil
	}
	if (token == "" && opt.AskedTLS) || (token != "" && token == saved.Token) {
		return ErrPlainToken
	}
	return nil
}

func ListenAddress(listen string) (string, error) {
	if _, err := strconv.Atoi(listen); err == nil {
		listen = ":" + listen
	}
	host, port, err := net.SplitHostPort(listen)
	p, perr := strconv.Atoi(port)
	if err != nil || perr != nil || p < 1 || p > 65535 || strings.ContainsAny(host, " \n") {
		return "", fmt.Errorf("listen on a port or host:port, not %q", listen)
	}
	return listen, nil
}

func Install(listen, token string, plain bool, opt Options, out io.Writer) error {
	saved, installed := savedSettings()
	if err := CheckMoveToHTTPS(saved, installed, token, plain, opt); err != nil {
		return err
	}
	if token == "" {
		if !installed {
			return errors.New("give the token from the dashboard's Add a server (-token); there is no agent on this machine to reinstall from")
		}
		if saved.Plain && !plain {
			fmt.Fprintln(out, "This agent serves plain HTTP and stays on it: to move it to HTTPS, run install again with a new token from the dashboard (-token).")
		}
		listen, token, plain = saved.Listen, saved.Token, saved.Plain
		opt = saved.Reinstall(opt)
		fmt.Fprintln(out, "Reinstalling with this machine's agent settings.")
	}
	if len(token) < MinToken {
		return ErrShortToken
	}
	if strings.ContainsAny(token, " \t\n\"'\\$") {
		return errors.New("the token may not contain spaces, quotes, backslashes or $")
	}
	listen, err := ListenAddress(listen)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("installing the agent needs root: run it with sudo")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if err := os.MkdirAll(StateDir, 0o755); err != nil {
		return err
	}
	if self != ExePath {
		if err := copyFile(self, ExePath); err != nil {
			return fmt.Errorf("copying the agent to %s: %w", ExePath, err)
		}
	}
	os.Remove(BinPath + ".link")
	if err := os.Symlink(ExePath, BinPath+".link"); err != nil {
		return err
	}
	if err := os.Rename(BinPath+".link", BinPath); err != nil {
		return err
	}
	if opt.Smart {
		InstallSmart(out)
	}
	firewall := FirewallOff
	if opt.Firewall && opt.LeavePort {
		firewall = ""
		fmt.Fprintln(out, "Leaving the firewall's open ports as they are: this agent's settings do not say whether its port was opened.")
	} else if opt.Firewall {
		firewall = OpenPort(listen, out)
		if firewall == "" && saved.Firewall != FirewallOff && saved.Firewall != "" {
			firewall = saved.Firewall
		}
		if firewall == "" {
			firewall = FirewallNone
		}
	}
	if opt.Firewall {
		InstallIPTables(out)
	}
	env := Settings{Listen: listen, Token: token, Plain: plain, Firewall: firewall, NoSmart: !opt.Smart, Other: saved.Other}
	if err := os.WriteFile(EnvPath, []byte(env.Env()), 0o600); err != nil {
		return err
	}
	os.Chmod(EnvPath, 0o600)
	if err := os.WriteFile(UnitPath, []byte(Unit()), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", UnitName}, {"restart", UnitName}} {
		if msg, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v %s", strings.Join(args, " "), err, strings.TrimSpace(string(msg)))
		}
	}
	scheme := "HTTPS"
	if plain {
		scheme = "plain HTTP"
	}
	fmt.Fprintf(out, "The agent is running as %s, serving %s on %s.\n", UnitName, scheme, listen)
	if !plain {
		fmt.Fprintln(out, "It updates itself to the dashboard's version.")
	}
	if firewall == "" || firewall == FirewallOff {
		fmt.Fprintln(out, "Make sure the dashboard's machine can reach that port; nothing else needs it.")
	}
	fmt.Fprintln(out, "On a cloud server, also allow the port in the provider's firewall (OVH, AWS, Hetzner and others filter before the server sees it).")
	return nil
}

func Uninstall(out io.Writer) error {
	if os.Geteuid() != 0 {
		return errors.New("removing the agent needs root: run it with sudo")
	}
	exec.Command("systemctl", "disable", "--now", UnitName).Run()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	(&firewall.Manager{}).Uninstall(ctx)
	(&ddos.Defender{}).Stop(ctx)
	cancel()
	if saved, ok := savedSettings(); ok && saved.Firewall != "" && saved.Firewall != FirewallOff && saved.Firewall != FirewallNone {
		ClosePort(saved.Firewall, saved.Listen, out)
	}
	for _, p := range []string{UnitPath, EnvPath, BinPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	os.RemoveAll(StateDir)
	exec.Command("systemctl", "daemon-reload").Run()
	fmt.Fprintln(out, "The agent is removed.")
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func savedSettings() (Settings, bool) {
	env, err := os.ReadFile(EnvPath)
	if err != nil {
		return Settings{}, false
	}
	return ParseSettings(string(env))
}

func ParseSettings(env string) (s Settings, ok bool) {
	s.Listen = ":" + strconv.Itoa(DefaultPort)
	for _, line := range strings.Split(env, "\n") {
		line = strings.TrimSpace(line)
		k, v, _ := strings.Cut(line, "=")
		switch {
		case line == "" || line == envHeader:
		case k == "AGENT_LISTEN":
			s.Listen = v
		case k == "AGENT_TOKEN":
			s.Token = v
		case k == "AGENT_TLS":
			s.Plain = v == "false"
		case k == "AGENT_FIREWALL":
			s.Firewall, s.FirewallSet = v, true
		case k == "AGENT_SMART":
			s.NoSmart = v == "off"
		default:
			s.Other = append(s.Other, line)
		}
	}
	return s, s.Token != ""
}

func (s Settings) Reinstall(opt Options) Options {
	if s.Firewall == FirewallOff {
		opt.Firewall = false
	}
	if !s.FirewallSet {
		opt.LeavePort = true
	}
	if s.NoSmart {
		opt.Smart = false
	}
	return opt
}

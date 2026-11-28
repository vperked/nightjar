package updates

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	aptLockPathRE   = regexp.MustCompile(`(?:Could not get lock|Unable to acquire the dpkg frontend lock) \(?(/[^\s(),]+)`)
	aptLockHolderRE = regexp.MustCompile(`held by process (\d+)(?: \(([^)]*)\))?`)
	dpkgInterrupted = regexp.MustCompile(`dpkg was interrupted, you must manually run`)
)

const aptWaitPolls = 300

type aptLock struct {
	path   string
	pid    int
	holder string
}

func findAptLock(out Output) (aptLock, bool) {
	text := out.Stderr + "\n" + out.Stdout
	m := aptLockPathRE.FindStringSubmatch(text)
	if m == nil {
		return aptLock{}, false
	}
	l := aptLock{path: strings.TrimRight(m[1], ".")}
	if h := aptLockHolderRE.FindStringSubmatch(text); h != nil {
		l.pid, _ = strconv.Atoi(h[1])
		l.holder = h[2]
	}
	return l, true
}

func (l aptLock) who() string {
	if l.holder != "" {
		return fmt.Sprintf("%s (process %d)", l.holder, l.pid)
	}
	if l.pid > 0 {
		return fmt.Sprintf("process %d", l.pid)
	}
	return "another program"
}

func isAptCommand(argv []string) bool {
	return len(argv) > 0 && (argv[0] == "apt-get" || argv[0] == "apt")
}

func (m *Manager) recoverApt(ctx context.Context, out Output) (ok bool, err error) {
	if l, found := findAptLock(out); found {
		return true, m.waitAptLock(ctx, l)
	}
	if dpkgInterrupted.MatchString(out.Stderr + out.Stdout) {
		noteStep(ctx, "Finishing an install that was interrupted earlier")
		return true, m.dpkgConfigure(ctx)
	}
	return false, nil
}

func (m *Manager) waitAptLock(ctx context.Context, l aptLock) error {
	if l.pid == 0 {
		l.pid = m.lockHolder(ctx, l.path)
	}
	if l.pid <= 1 {
		return fmt.Errorf("%s is locked and Nightjar could not tell which program holds it", l.path)
	}
	noteStep(ctx, fmt.Sprintf("Waiting up to %s for %s to finish with the package manager", aptWaitPolls*m.opt.Poll, l.who()))
	if !m.waitExit(ctx, l.pid, aptWaitPolls) {
		return fmt.Errorf("the package manager is busy: %s still holds %s", l.who(), l.path)
	}
	return nil
}

func (m *Manager) dpkgConfigure(ctx context.Context) error {
	_, err := m.run(ctx, Command{Argv: []string{"dpkg", "--configure", "-a"}, Env: aptEnv, Root: true, Timeout: 10 * time.Minute})
	return err
}

func (m *Manager) lockHolder(ctx context.Context, path string) int {
	out, err := m.run(ctx, Command{Argv: []string{"fuser", path}, Root: true}, 1)
	if err != nil {
		return 0
	}
	for _, f := range strings.Fields(out.Stdout) {
		if pid, err := strconv.Atoi(strings.TrimRight(f, "cefFrm")); err == nil && pid > 1 {
			return pid
		}
	}
	return 0
}

func (m *Manager) waitExit(ctx context.Context, pid, polls int) bool {
	for i := 0; ; i++ {
		out, err := m.opt.Run(ctx, Command{Argv: []string{"kill", "-0", strconv.Itoa(pid)}, Root: true, Timeout: 10 * time.Second})
		if err == nil && out.Code != 0 {
			return true
		}
		if i == polls || !sleep(ctx, m.opt.Poll) {
			return false
		}
	}
}

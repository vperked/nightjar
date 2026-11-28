package agent

// Self-update: when an agent reports a different build, the dashboard POSTs its own to UpdatePath
// over HTTPS with the token. The agent accepts it only if the SHA-256 matches, it is a Linux
// program for this processor, and the agent can replace itself. It then swaps the file in and exits
// for systemd to restart; an agent run by hand starts the new build in place.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// UpdatePath is where the dashboard sends a new build.
const UpdatePath = "/v1/update"

// BuildHeader carries the SHA-256 of the build being sent.
const BuildHeader = "X-Agent-Build"

// maxBuild is the most an update may be; the agent is about 8 MB.
const maxBuild = 64 << 20

// Self is the running agent's own file, for updating it.
type Self struct {
	Path string // the agent program
	Hash string // its SHA-256, hex; read with Build while serving
	// Restart is called once a new build is in place. By default it exits for systemd to restart
	// the agent, or re-execs in place when nothing would.
	Restart func()
	// Starts, when set, runs a new build before it replaces the program and returns why it won't
	// start. FindSelf sets it to run "nightjar-agent version".
	Starts func(path string) error

	// mu serialises updates and guards Hash with the file it names.
	mu sync.Mutex
}

// Build is the SHA-256 of the build in place.
func (s *Self) Build() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Hash
}

// FindSelf hashes the running program.
func FindSelf() (*Self, error) {
	p, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if p, err = filepath.EvalSymlinks(p); err != nil {
		return nil, err
	}
	h, err := hashFile(p)
	if err != nil {
		return nil, err
	}
	return &Self{Path: p, Hash: h, Starts: startsCheck}, nil
}

// startsCheck runs a build's "version" command, rejecting builds that cannot run here (newer kernel
// or libc, or a crash at start) while the current agent is still running.
func startsCheck(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").CombinedOutput()
	if err != nil || !bytes.HasPrefix(out, []byte("nightjar-agent ")) {
		return fmt.Errorf("the new build does not start on this machine: %s", strings.TrimSpace(cmp.Or(string(out), fmt.Sprint(err))))
	}
	return nil
}

// Previous is where the replaced build is kept, for a manual rollback.
func (s *Self) Previous() string { return s.Path + ".previous" }

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CanUpdate reports whether the agent can replace its own file, i.e. its directory is writable.
func (s *Self) CanUpdate() bool {
	if s == nil {
		return false
	}
	f, err := os.CreateTemp(filepath.Dir(s.Path), ".write-test-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// machines maps GOARCH to the ELF machine type.
var machines = map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}

// Apply checks a build and puts it in place of the running one.
func (s *Self) Apply(build []byte, hash string) error {
	sum := sha256.Sum256(build)
	if hex.EncodeToString(sum[:]) != hash {
		return errors.New("the build does not match its hash")
	}
	f, err := elf.NewFile(bytes.NewReader(build))
	if err != nil {
		return errors.New("that is not a Linux program")
	}
	defer f.Close()
	// ET_DYN covers position-independent executables.
	if want, ok := machines[runtime.GOARCH]; !ok || f.Machine != want || (f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN) {
		return fmt.Errorf("that build is not for this machine (%s)", runtime.GOARCH)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if hash == s.Hash {
		return nil
	}
	// Written to disk beside the program before the swap, so the program is only ever one whole
	// build.
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), "."+filepath.Base(s.Path)+".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(build); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if s.Starts != nil {
		if err := s.Starts(tmp.Name()); err != nil {
			return err
		}
	}
	// Keep the replaced build, as a hard link where the disk allows.
	os.Remove(s.Previous())
	if err := os.Link(s.Path, s.Previous()); err != nil {
		if err := copyFile(s.Path, s.Previous()); err != nil {
			slog.Warn("could not keep the build being replaced", "path", s.Previous(), "err", err)
		}
	}
	if err := os.Rename(tmp.Name(), s.Path); err != nil {
		return err
	}
	s.Hash = hash
	slog.Info("new build in place; the one it replaced is kept", "previous", s.Previous())
	return nil
}

// supervised reports whether a service manager restarts the agent on exit; systemd sets
// INVOCATION_ID.
func supervised() bool {
	return os.Getenv("INVOCATION_ID") != ""
}

// restart starts the new build: exit under systemd (Restart=always), else re-exec in place.
func (s *Self) restart() {
	if supervised() {
		os.Exit(0)
	}
	if err := syscall.Exec(s.Path, os.Args, os.Environ()); err != nil {
		// Keeps running; the new build starts next time.
		slog.Error("could not start the new build", "path", s.Path, "err", err)
	}
}

// updateHandler accepts a new build from the dashboard. HTTPS only: over plain HTTP anyone on the
// path could swap in their own program. Refused while busy names an update under way, which a
// restart would leave unrecorded; the dashboard retries.
func updateHandler(self *Self, busy func() string, authorized func(*http.Request) bool, secure bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case !secure:
			http.Error(w, "this agent serves plain HTTP; reinstall it with HTTPS to have it update itself", http.StatusForbidden)
			return
		case self == nil || !self.CanUpdate():
			http.Error(w, "this agent cannot replace itself; reinstall it once (sudo nightjar-agent install) to have it update itself", http.StatusConflict)
			return
		}
		if name := busy(); name != "" {
			http.Error(w, "busy updating "+name+"; try again when it is done", http.StatusConflict)
			return
		}
		// A build over a slow link takes longer than readings do.
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Minute))
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		build, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBuild))
		if err != nil {
			http.Error(w, "could not read the build: "+err.Error(), http.StatusBadRequest)
			return
		}
		// Reading may have taken long enough for an update to begin.
		if name := busy(); name != "" {
			http.Error(w, "busy updating "+name+"; try again when it is done", http.StatusConflict)
			return
		}
		if err := self.Apply(build, r.Header.Get(BuildHeader)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Write([]byte("updated; restarting\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		restart := self.Restart
		if restart == nil {
			restart = self.restart
		}
		// Re-check before restarting: wait for an update that began meanwhile (the new build is
		// already in place).
		time.AfterFunc(500*time.Millisecond, func() {
			for said := false; busy() != ""; said = true {
				if !said {
					slog.Info("the new build starts when the update under way is done", "updating", busy())
				}
				time.Sleep(restartPoll)
			}
			restart()
		})
	}
}

// restartPoll is how often a restart waiting on an update checks again.
const restartPoll = 2 * time.Second

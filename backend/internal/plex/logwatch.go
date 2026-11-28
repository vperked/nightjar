package plex

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

const (
	serverLog         = "Plex Media Server.log"
	crashDir          = "Crash Reports"
	maxFailureSamples = 5
	maxRead           = 8 << 20
)

var (
	missingFileRE = regexp.MustCompile(` ERROR - .*Couldn't find the file to stream: (.+)$`)
	databaseRE    = regexp.MustCompile(`(?i) ERROR - .*(database disk image is malformed|SQLITE_CORRUPT|file is not a database)`)
)

type Crash struct {
	Process string
	Version string
	Path    string
}

type Failures struct {
	MissingFiles []string
	MissingCount int
	Database     []string
	Crashes      []Crash
}

func (f Failures) Empty() bool {
	return f.MissingCount == 0 && len(f.Database) == 0 && len(f.Crashes) == 0
}

type LogWatcher struct {
	dir string

	mu      sync.Mutex
	file    *os.File
	pending []byte
	started bool
	dumps   map[string]bool
}

func NewLogWatcher(dir string) *LogWatcher {
	return &LogWatcher{dir: dir}
}

func (w *LogWatcher) Poll() Failures {
	w.mu.Lock()
	defer w.mu.Unlock()
	var f Failures
	w.readLog(&f)
	w.scanCrashes(&f)
	w.started = true
	return f
}

func (w *LogWatcher) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		w.file.Close()
		w.file = nil
	}
}

func (w *LogWatcher) readLog(f *Failures) {
	path := filepath.Join(w.dir, "Logs", serverLog)
	if w.file == nil {
		file, err := os.Open(path)
		if err != nil {
			return
		}
		w.file, w.pending = file, nil
		if !w.started {
			file.Seek(0, io.SeekEnd)
			return
		}
	}
	if !w.drain(f) {
		return
	}
	cur, err1 := w.file.Stat()
	now, err2 := os.Stat(path)
	if err1 != nil || err2 != nil || !os.SameFile(cur, now) {
		w.file.Close()
		w.file = nil
		if err2 == nil {
			w.readLog(f)
		}
		return
	}
	if pos, err := w.file.Seek(0, io.SeekCurrent); err == nil && now.Size() < pos {
		w.file.Seek(0, io.SeekStart)
		w.pending = nil
		w.drain(f)
	}
}

func (w *LogWatcher) drain(f *Failures) bool {
	lr := &io.LimitedReader{R: w.file, N: maxRead}
	r := bufio.NewReaderSize(lr, 64<<10)
	for {
		chunk, err := r.ReadSlice('\n')
		if len(chunk) > 0 {
			if chunk[len(chunk)-1] != '\n' {
				w.pending = append(w.pending, chunk...)
			} else {
				line := chunk
				if len(w.pending) > 0 {
					line = append(w.pending, chunk...)
					w.pending = nil
				}
				if line = bytes.TrimRight(line, "\r\n"); bytes.Contains(line, errorMark) {
					classify(string(line), f)
				}
			}
		}
		if err != nil && err != bufio.ErrBufferFull {
			return lr.N > 0
		}
	}
}

var errorMark = []byte(" ERROR - ")

func classify(line string, f *Failures) {
	if !strings.Contains(line, " ERROR - ") {
		return
	}
	if m := missingFileRE.FindStringSubmatch(line); m != nil {
		f.MissingCount++
		path := strings.TrimSpace(m[1])
		for _, p := range f.MissingFiles {
			if p == path {
				return
			}
		}
		if len(f.MissingFiles) < maxFailureSamples {
			f.MissingFiles = append(f.MissingFiles, path)
		}
		return
	}
	if databaseRE.MatchString(line) && len(f.Database) < maxFailureSamples {
		if i := strings.Index(line, " ERROR - "); i >= 0 {
			line = line[i+len(" ERROR - "):]
		}
		f.Database = append(f.Database, line)
	}
}

func (w *LogWatcher) scanCrashes(f *Failures) {
	root := filepath.Join(w.dir, crashDir)
	seen := map[string]bool{}
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".dmp" {
			return nil
		}
		seen[path] = true
		if w.started && !w.dumps[path] {
			c := Crash{Path: path}
			if rel, err := filepath.Rel(root, path); err == nil {
				if parts := strings.Split(rel, string(filepath.Separator)); len(parts) == 3 {
					c.Version, c.Process = parts[0], parts[1]
				}
			}
			f.Crashes = append(f.Crashes, c)
		}
		return nil
	})
	w.dumps = seen
}

func FolderState(path string) string {
	_, err := os.Stat(filepath.Dir(path))
	switch {
	case err == nil:
		return ""
	case os.IsNotExist(err):
		return "missing"
	case errors.Is(err, syscall.EIO):
		return "unreadable (I/O error)"
	default:
		return "unreadable"
	}
}

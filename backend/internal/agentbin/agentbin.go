// Package agentbin embeds the agent builds so the dashboard can serve them and they match its
// version.
//
// `make agent` writes gzipped builds into dist/; a plain `go build` embeds none.
package agentbin

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"slices"
	"sync"
)

//go:embed all:dist
var dist embed.FS

// Arches are the architectures the agent is built for.
var Arches = []string{"amd64", "arm64"}

// Build is one embedded agent.
type Build struct {
	Arch string `json:"arch"`
	File string `json:"file"` // name to save it as
	Size int64  `json:"size"` // unpacked, in bytes
}

// FileName is the file name of the agent for arch.
func FileName(arch string) string { return "nightjar-agent-linux-" + arch }

func path(arch string) string { return "dist/" + FileName(arch) + ".gz" }

// Builds lists the embedded agents.
func Builds() []Build {
	out := []Build{}
	for _, arch := range Arches {
		raw, err := dist.ReadFile(path(arch))
		if err != nil || len(raw) < 4 {
			continue
		}
		// gzip ends with the unpacked size modulo 4 GiB, which an agent never nears.
		out = append(out, Build{Arch: arch, File: FileName(arch), Size: int64(binary.LittleEndian.Uint32(raw[len(raw)-4:]))})
	}
	return out
}

var ErrNotBuilt = errors.New("this monitor was built without the agent inside; run `make build` (or `make agent`) and restart it")

// Open unpacks the agent for arch as it is read.
func Open(arch string) (io.ReadCloser, Build, error) {
	i := slices.IndexFunc(Builds(), func(b Build) bool { return b.Arch == arch })
	if i < 0 {
		return nil, Build{}, ErrNotBuilt
	}
	f, err := dist.Open(path(arch))
	if err != nil {
		return nil, Build{}, err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, Build{}, err
	}
	return readCloser{gz, f}, Builds()[i], nil
}

type readCloser struct {
	*gzip.Reader
	f fs.File
}

func (r readCloser) Close() error {
	r.Reader.Close()
	return r.f.Close()
}

// hashes caches each build's SHA-256, since every poll checks it but sending a build is rare.
var hashes sync.Map // arch → hex

// Hash is the SHA-256 of the unpacked agent for arch.
func Hash(arch string) (string, error) {
	if h, ok := hashes.Load(arch); ok {
		return h.(string), nil
	}
	rc, _, err := Open(arch)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, rc); err != nil {
		return "", err
	}
	h := hex.EncodeToString(sum.Sum(nil))
	hashes.Store(arch, h)
	return h, nil
}

// Load returns the unpacked agent for arch with its SHA-256 in hex; it is read afresh each time.
func Load(arch string) ([]byte, string, error) {
	rc, _, err := Open(arch)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	hashes.Store(arch, h)
	return data, h, nil
}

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

var Arches = []string{"amd64", "arm64"}

type Build struct {
	Arch string `json:"arch"`
	File string `json:"file"`
	Size int64  `json:"size"`
}

func FileName(arch string) string { return "nightjar-agent-linux-" + arch }

func path(arch string) string { return "dist/" + FileName(arch) + ".gz" }

func Builds() []Build {
	out := []Build{}
	for _, arch := range Arches {
		raw, err := dist.ReadFile(path(arch))
		if err != nil || len(raw) < 4 {
			continue
		}
		out = append(out, Build{Arch: arch, File: FileName(arch), Size: int64(binary.LittleEndian.Uint32(raw[len(raw)-4:]))})
	}
	return out
}

var ErrNotBuilt = errors.New("this monitor was built without the agent inside; run `make build` (or `make agent`) and restart it")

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

var hashes sync.Map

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

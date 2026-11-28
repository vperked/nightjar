package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Kind string

const (
	KindSystem  Kind = "system"
	KindSnap    Kind = "snap"
	KindApt     Kind = "apt"
	KindArr     Kind = "arr"
	KindGit     Kind = "git"
	KindRelease Kind = "release"
)

var Kinds = []Kind{KindSystem, KindSnap, KindApt, KindArr, KindGit, KindRelease}

type Spec struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    Kind   `json:"kind"`
	Auto    bool   `json:"auto"`
	Paused  bool   `json:"paused"`
	Unit    string `json:"unit,omitempty"`
	Restart bool   `json:"restart,omitempty"`

	Package string `json:"package,omitempty"`

	URL        string `json:"url,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
	ConfigFile string `json:"config_file,omitempty"`

	Dir string `json:"dir,omitempty"`

	Repo      string `json:"repo,omitempty"`
	TagPrefix string `json:"tag_prefix,omitempty"`

	Asset     string `json:"asset,omitempty"`
	AssetRepo string `json:"asset_repo,omitempty"`

	VersionCommand string `json:"version_command,omitempty"`
	UpdateCommand  string `json:"update_command,omitempty"`

	Self bool `json:"self,omitempty"`
}

var (
	idRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	repoRE  = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	unitRE  = regexp.MustCompile(`^\w[\w@.:-]*$`)
	pkgRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
	assetRE = regexp.MustCompile(`^[\w][\w.+-]{0,199}$`)

	ErrNotFound = errors.New("no update target with that id")
	ErrExists   = errors.New("an update target with that id already exists")
	ErrBusy     = errors.New("it is being updated; try again when that finishes")
)

func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if reservedIDs[s] {
		s += "-target"
	}
	return s
}

var reservedIDs = map[string]bool{"settings": true}

var ErrReservedID = errors.New(`the id "settings" is kept for the update settings; give the target another`)

func ParseSpec(data []byte) (Spec, error) {
	var s Spec
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("invalid update target: %v", err)
	}
	return s, s.normalize()
}

func (s *Spec) normalize() error {
	for _, p := range []*string{&s.ID, &s.Name, &s.Unit, &s.Package, &s.URL, &s.APIKey, &s.ConfigFile, &s.Dir, &s.Repo, &s.TagPrefix, &s.VersionCommand, &s.UpdateCommand, &s.Asset, &s.AssetRepo} {
		*p = strings.TrimSpace(*p)
	}
	s.URL = strings.TrimRight(s.URL, "/")
	if s.ID == "" {
		s.ID = Slug(s.Name)
	}
	switch {
	case s.Name == "":
		return errors.New("name is required")
	case !idRE.MatchString(s.ID):
		return errors.New("id must be lowercase letters, digits and dashes")
	case s.Unit != "" && !unitRE.MatchString(s.Unit):
		return fmt.Errorf("%q is not a systemd unit name", s.Unit)
	}
	switch s.Kind {
	case KindSystem, KindSnap:
	case KindApt:
		if !pkgRE.MatchString(s.Package) {
			return errors.New("package must be a Debian package name")
		}
	case KindArr:
		if s.URL == "" && s.ConfigFile == "" {
			return errors.New("give the app's URL and API key, or its config.xml")
		}
	case KindGit:
		if s.Dir == "" {
			return errors.New("the checkout's directory is required")
		}
	case KindRelease:
		if !repoRE.MatchString(s.Repo) {
			return errors.New("repository must look like owner/name")
		}
		if s.VersionCommand == "" {
			return errors.New("a command that prints the installed version is required")
		}
		if s.Asset != "" && !assetRE.MatchString(s.Asset) {
			return errors.New("asset must be a release file's name")
		}
		if s.AssetRepo != "" && !repoRE.MatchString(s.AssetRepo) {
			return errors.New("asset repository must look like owner/name")
		}
	default:
		return fmt.Errorf("kind must be one of %v", Kinds)
	}
	return nil
}

func (s Spec) CanUpdate() bool { return s.Kind != KindRelease || s.UpdateCommand != "" }

func (s Spec) Commands() [4]string {
	return [4]string{s.VersionCommand, s.UpdateCommand, s.Dir, s.ConfigFile}
}

type Locked struct {
	Commands         [4]string
	Repo, TagPrefix  string
	Asset, AssetRepo string
	Unit             string
	Restart, Self    bool
	URL              string
}

func (s Spec) KeepUnsent(old Spec) Spec {
	if s.Asset == "" && s.UpdateCommand == old.UpdateCommand {
		s.Asset, s.AssetRepo = old.Asset, old.AssetRepo
	}
	return s
}

func (s Spec) Locked() Locked {
	return Locked{Commands: s.Commands(), Repo: s.Repo, TagPrefix: s.TagPrefix, Asset: s.Asset, AssetRepo: s.AssetRepo, Unit: s.Unit, Restart: s.Restart, Self: s.Self, URL: s.URL}
}

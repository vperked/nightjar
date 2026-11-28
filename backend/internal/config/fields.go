package config

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Kind string

const (
	KindBool   Kind = "bool"
	KindInt    Kind = "int"
	KindNumber Kind = "number"
	KindText   Kind = "text"
	KindSecret Kind = "secret"
	KindList   Kind = "list"
)

type Field struct {
	Key      string   `json:"key"`
	Group    string   `json:"group"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Kind     Kind     `json:"kind"`
	Default  string   `json:"default"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Options  []string `json:"options,omitempty"`
	Startup  bool     `json:"startup,omitempty"`
	Live     bool     `json:"live,omitempty"`
	Advanced bool     `json:"advanced,omitempty"`

	parse   func(raw string) error
	format  func() string
	present func() bool
}

func (f Field) Value() string { return f.format() }

func (f Field) IsSet() bool { return f.present() }

func (f Field) Set(raw string) error {
	if len(raw) > maxEnvValueLength {
		return fmt.Errorf("longer than %d characters", maxEnvValueLength)
	}
	return f.parse(strings.TrimSpace(raw))
}

func (f Field) withFormat(format func() string) Field {
	f.format = format
	f.present = func() bool { return format() != "" }
	return f
}

func (f Field) describe(label, unit, help string) Field {
	f.Label, f.Unit, f.Help = label, unit, help
	return f
}

func (f Field) startup() Field {
	f.Startup = true
	return f
}

func bounds(min, max *float64, v float64) error {
	if min != nil && v < *min {
		return fmt.Errorf("must be at least %g", *min)
	}
	if max != nil && v > *max {
		return fmt.Errorf("must be at most %g", *max)
	}
	return nil
}

func limits(b []float64) (min, max *float64) {
	if len(b) > 0 {
		min = &b[0]
	}
	if len(b) > 1 {
		max = &b[1]
	}
	return min, max
}

func number(dst *float64, key string, def float64, b ...float64) Field {
	f := Field{Key: key, Kind: KindNumber, Default: strconv.FormatFloat(def, 'f', -1, 64)}
	f.Min, f.Max = limits(b)
	f.parse = func(raw string) error {
		if raw == "" {
			*dst = def
			return nil
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%q is not a number", raw)
		}
		if err := bounds(f.Min, f.Max, v); err != nil {
			return err
		}
		*dst = v
		return nil
	}
	return f.withFormat(func() string { return strconv.FormatFloat(*dst, 'f', -1, 64) })
}

func integer(dst *int, key string, def int, b ...float64) Field {
	f := Field{Key: key, Kind: KindInt, Default: strconv.Itoa(def)}
	f.Min, f.Max = limits(b)
	f.parse = func(raw string) error {
		if raw == "" {
			*dst = def
			return nil
		}
		v, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("%q is not a whole number", raw)
		}
		if err := bounds(f.Min, f.Max, float64(v)); err != nil {
			return err
		}
		*dst = v
		return nil
	}
	return f.withFormat(func() string { return strconv.Itoa(*dst) })
}

func boolean(dst *bool, key string, def bool) Field {
	f := Field{Key: key, Kind: KindBool, Default: strconv.FormatBool(def)}
	f.parse = func(raw string) error {
		switch strings.ToLower(raw) {
		case "":
			*dst = def
		case "true", "1", "yes", "on":
			*dst = true
		case "false", "0", "no", "off":
			*dst = false
		default:
			return fmt.Errorf("%q is not true or false", raw)
		}
		return nil
	}
	return f.withFormat(func() string { return strconv.FormatBool(*dst) })
}

func text(dst *string, key, def string) Field {
	f := Field{Key: key, Kind: KindText, Default: def}
	f.parse = func(raw string) error {
		if raw == "" {
			raw = def
		}
		*dst = raw
		return nil
	}
	return f.withFormat(func() string { return *dst })
}

func choice(dst *string, key, def string, options []string, aliases map[string]string) Field {
	f := text(dst, key, def)
	f.Options = options
	f.parse = func(raw string) error {
		if raw == "" {
			raw = def
		}
		if a, ok := aliases[strings.ToUpper(raw)]; ok {
			raw = a
		}
		i := slices.IndexFunc(options, func(o string) bool { return strings.EqualFold(o, raw) })
		if i < 0 {
			return fmt.Errorf("must be one of %s", strings.Join(options, ", "))
		}
		*dst = options[i]
		return nil
	}
	return f
}

func secret(dst *string, key string) Field {
	f := text(dst, key, "")
	f.Kind = KindSecret
	f.format = func() string { return "" }
	f.present = func() bool { return *dst != "" }
	return f
}

func (f Field) atLeast(n int) Field {
	parse := f.parse
	f.parse = func(raw string) error {
		if raw != "" && len([]rune(raw)) < n {
			return fmt.Errorf("must be at least %d characters", n)
		}
		return parse(raw)
	}
	return f
}

func list(dst *[]string, key, def string) Field {
	f := Field{Key: key, Kind: KindList, Default: def}
	f.parse = func(raw string) error {
		if raw == "" {
			raw = def
		}
		*dst = splitList(raw)
		return nil
	}
	return f.withFormat(func() string { return strings.Join(*dst, ", ") })
}

func group(name string, fields ...Field) []Field {
	for i := range fields {
		fields[i].Group = name
	}
	return fields
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var hostNameRE = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

func CheckHostName(name string) error {
	if len(name) > 253 || !hostNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a domain name such as status.example.com (no https://, port or path)", name)
	}
	return nil
}

func hostName(dst *string, key string) Field {
	f := text(dst, key, "")
	f.parse = func(raw string) error {
		raw = strings.TrimSuffix(strings.ToLower(raw), ".")
		raw = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://"), "/")
		if raw != "" {
			if err := CheckHostName(raw); err != nil {
				return err
			}
		}
		*dst = raw
		return nil
	}
	return f
}

var reservedPaths = []string{"api", "assets", "health", "services", "incidents", "system", "plex", "network", "servers", "qbittorrent",
	"updates", "apps", "logs", "docs", "notifications", "settings", "setup", "status-page", "plugins", "boot.js", "favicon.ico", "index.html"}

var pagePathRE = regexp.MustCompile(`^/[a-z0-9][a-z0-9-]{0,39}$`)

func CheckPagePath(p string) error {
	if !pagePathRE.MatchString(p) {
		return fmt.Errorf("%q is not a path such as /uptime: one word of lower-case letters, digits and hyphens after the /", p)
	}
	if slices.Contains(reservedPaths, strings.TrimPrefix(p, "/")) {
		return fmt.Errorf("%s is one of the dashboard's own pages", p)
	}
	return nil
}

func pagePath(dst *string, key, def string) Field {
	f := text(dst, key, def)
	f.parse = func(raw string) error {
		if raw == "/" {
			return fmt.Errorf("/ is the dashboard itself; give the status page a path of its own, such as /uptime")
		}
		raw = strings.ToLower(strings.TrimSuffix(raw, "/"))
		if raw == "" {
			raw = def
		}
		if !strings.HasPrefix(raw, "/") {
			raw = "/" + raw
		}
		if err := CheckPagePath(raw); err != nil {
			return err
		}
		*dst = raw
		return nil
	}
	return f
}

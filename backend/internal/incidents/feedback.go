package incidents

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"nightjar/internal/storage"
)

type Feedback struct {
	Verdict  string   `json:"verdict"`
	Kind     string   `json:"kind"`
	Actual   string   `json:"actual,omitempty"`
	Note     string   `json:"note,omitempty"`
	Subjects []string `json:"subjects"`
	At       float64  `json:"at"`
}

var Kinds = []string{"memory", "disk", "hardware", "restart", "crash", "network", "change", "overload", "check", "first"}

var habit = map[string]string{
	"memory": "memory running out", "disk": "a full disk", "hardware": "a hardware fault", "restart": "the machine restarting",
	"crash": "a crashed service or container", "network": "the network", "change": "a change made just before", "overload": "an overloaded processor",
}

type Learned map[string]map[string]int

func Learn(all []Feedback) Learned {
	l := Learned{}
	bump := func(subject, kind string, n int) {
		if kind == "" || kind == "first" {
			return
		}
		if l[subject] == nil {
			l[subject] = map[string]int{}
		}
		l[subject][kind] += n
	}
	for _, f := range all {
		for _, s := range f.Subjects {
			if f.Verdict == "right" {
				bump(s, f.Kind, 2)
				continue
			}
			bump(s, f.Kind, -2)
			bump(s, f.Actual, 2)
		}
	}
	return l
}

func (f *Feedback) Validate() error {
	f.Note = strings.TrimSpace(f.Note)
	if f.Verdict != "right" && f.Verdict != "wrong" {
		return fmt.Errorf("the verdict must be right or wrong")
	}
	if f.Actual != "" && !slices.Contains(Kinds, f.Actual) {
		return fmt.Errorf("%q is not a kind of cause", f.Actual)
	}
	if f.Verdict == "right" {
		f.Actual = ""
	}
	if len(f.Note) > 2000 {
		return fmt.Errorf("the note is longer than 2000 characters")
	}
	return nil
}

func (inc Incident) Subjects() []string {
	out := []string{}
	for _, a := range inc.Affected {
		if s := cmp.Or(a.Subject, a.Label); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

type Notice struct {
	ID        int64    `json:"id"`
	Title     string   `json:"title"`
	Text      string   `json:"text"`
	Started   float64  `json:"started"`
	Ended     *float64 `json:"ended"`
	Published bool     `json:"published"`
	Updated   float64  `json:"updated,omitempty"`
}

func (n *Notice) Validate() error {
	n.Title, n.Text = strings.TrimSpace(n.Title), strings.TrimSpace(n.Text)
	if n.Title == "" || len(n.Title) > 120 {
		return fmt.Errorf("a notice needs a title of up to 120 characters")
	}
	if len(n.Text) > 1000 {
		return fmt.Errorf("the text is longer than 1000 characters")
	}
	return nil
}

var plain = map[string]string{
	"memory": "the server ran out of memory", "disk": "a disk on the server filled up", "hardware": "a hardware fault",
	"restart": "the server restarted", "crash": "a service on the server crashed", "network": "a network problem",
	"change": "a change made to the server", "overload": "the server was overloaded",
}

func Draft(inc Incident, public map[string]string, now float64) (Notice, bool) {
	var names []string
	for _, a := range inc.Affected {
		if a.Kind != "check" {
			continue
		}
		if p, ok := public[a.Label]; ok && !slices.Contains(names, p) {
			names = append(names, p)
		}
	}
	if len(names) == 0 {
		return Notice{}, false
	}
	who := names[0]
	switch {
	case len(names) == 2:
		who = names[0] + " and " + names[1]
	case len(names) > 2:
		who = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	verb := "was"
	if len(names) > 1 {
		verb = "were"
	}
	end := now
	if inc.Ended != nil {
		end = *inc.Ended
	}
	day := time.Unix(int64(inc.Started), 0).Format("Monday")
	n := Notice{ID: inc.ID, Started: inc.Started, Ended: inc.Ended}
	if inc.Ended == nil {
		n.Title = who + " unavailable"
		n.Text = fmt.Sprintf("%s %s unavailable from %s.", who, verb, time.Unix(int64(inc.Started), 0).Format("15:04"))
	} else {
		n.Title = who + " outage"
		n.Text = fmt.Sprintf("%s %s unavailable for %s on %s.", who, verb, words(end-inc.Started), day)
	}
	if inc.Cause != nil && plain[inc.Cause.Kind] != "" {
		n.Text += " The cause was " + plain[inc.Cause.Kind] + "."
	}
	repaired := slices.ContainsFunc(inc.Events, func(e Event) bool { return e.Role == "action" && e.Severity != "warning" })
	switch {
	case inc.Ended == nil:
		n.Text += " We are working on it."
	case repaired:
		n.Text += " It was fixed automatically."
	default:
		n.Text += " It is resolved."
	}
	return n, true
}

func words(seconds float64) string {
	m := int(math.Round(seconds / 60))
	plural := func(n int, w string) string {
		if n == 1 {
			return "1 " + w
		}
		return fmt.Sprintf("%d %ss", n, w)
	}
	switch {
	case m < 1:
		return "under a minute"
	case m < 60:
		return plural(m, "minute")
	case m%60 == 0:
		return plural(m/60, "hour")
	}
	return plural(m/60, "hour") + " and " + plural(m%60, "minute")
}

const (
	feedbackKey = "incidents.feedback"
	noticesKey  = "incidents.notices"
)

func load[T any](store *storage.Store, key string) (map[int64]T, error) {
	out := map[int64]T{}
	raw, err := store.MetaValue(key)
	if err != nil {
		return out, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return out, fmt.Errorf("the stored %s are unreadable: %w", strings.TrimPrefix(key, "incidents."), err)
		}
	}
	return out, nil
}

var keeping sync.Mutex

func keep[T any](store *storage.Store, key string, id int64, v *T) error {
	keeping.Lock()
	defer keeping.Unlock()
	all, err := load[T](store, key)
	if err != nil {
		return err
	}
	if v == nil {
		delete(all, id)
	} else {
		all[id] = *v
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return store.SetMeta(key, string(data))
}

func AllFeedback(store *storage.Store) map[int64]Feedback {
	all, _ := load[Feedback](store, feedbackKey)
	return all
}

func SetFeedback(store *storage.Store, id int64, f *Feedback) error {
	return keep(store, feedbackKey, id, f)
}

func LearnedFrom(store *storage.Store) Learned {
	return Learn(slices.Collect(maps.Values(AllFeedback(store))))
}

func AllNotices(store *storage.Store) map[int64]Notice {
	all, _ := load[Notice](store, noticesKey)
	return all
}

func SetNotice(store *storage.Store, id int64, n *Notice) error {
	return keep(store, noticesKey, id, n)
}

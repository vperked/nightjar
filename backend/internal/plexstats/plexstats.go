package plexstats

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nightjar/internal/plex"
	"nightjar/internal/storage"
)

type Count struct {
	Name  string  `json:"name"`
	N     int     `json:"n"`
	Hours float64 `json:"hours,omitempty"`
}

type Added struct {
	Library string `json:"library"`
	Items   int    `json:"items"`
	Label   string `json:"label"`
}

type Stats struct {
	Days       int        `json:"days"`
	From       float64    `json:"from"`
	To         float64    `json:"to"`
	Plays      int        `json:"plays"`
	Hours      float64    `json:"hours"`
	Users      []Count    `json:"users"`
	Titles     []Count    `json:"titles"`
	Players    []Count    `json:"players"`
	Peak       int        `json:"peak"`
	PeakAt     float64    `json:"peak_at"`
	Transcoded *float64   `json:"transcoded"`
	Remote     *float64   `json:"remote"`
	Reasons    []Count    `json:"reasons"`
	Weekdays   [7]float64 `json:"weekdays"`
	Watched    int        `json:"watched"`
	Viewers    []Count    `json:"viewers"`
	Finished   []Count    `json:"finished"`
	History    string     `json:"history,omitempty"`
	Added      []Added    `json:"added"`
}

const librariesKey = "plex.libraries"

type shelf struct {
	Day       string         `json:"day"`
	Libraries []plex.Library `json:"libraries"`
}

func RecordLibraries(store *storage.Store, libs []plex.Library, now time.Time) {
	if len(libs) == 0 {
		return
	}
	var all []shelf
	json.Unmarshal([]byte(store.Meta(librariesKey)), &all)
	day := now.Format("2006-01-02")
	if n := len(all); n > 0 && all[n-1].Day == day {
		all[n-1].Libraries = libs
	} else {
		all = append(all, shelf{day, libs})
	}
	if len(all) > 62 {
		all = all[len(all)-62:]
	}
	data, _ := json.Marshal(all)
	store.SetMeta(librariesKey, string(data))
}

func added(store *storage.Store, now []plex.Library, since time.Time) []Added {
	out := []Added{}
	var all []shelf
	json.Unmarshal([]byte(store.Meta(librariesKey)), &all)
	day := since.Format("2006-01-02")
	i := slices.IndexFunc(all, func(s shelf) bool { return s.Day >= day })
	if i < 0 || len(now) == 0 {
		return out
	}
	then := map[string]plex.Library{}
	for _, l := range all[i].Libraries {
		then[l.Key] = l
	}
	labels := map[string]string{"movie": "movies", "show": "shows", "artist": "artists", "photo": "photos"}
	for _, l := range now {
		was, ok := then[l.Key]
		if !ok {
			continue
		}
		if l.ChildCount > was.ChildCount && l.ChildLabel != "" {
			out = append(out, Added{l.Title, l.ChildCount - was.ChildCount, l.ChildLabel})
		} else if l.Count > was.Count {
			out = append(out, Added{l.Title, l.Count - was.Count, cmp.Or(labels[l.Type], "items")})
		}
	}
	slices.SortFunc(out, func(a, b Added) int { return cmp.Or(b.Items-a.Items, strings.Compare(a.Library, b.Library)) })
	return out
}

func Make(store *storage.Store, mon *plex.Monitor, days int, now time.Time) Stats {
	to := float64(now.Unix())
	from := to - float64(days)*86400
	st := Stats{Days: days, From: from, To: to, Users: []Count{}, Titles: []Count{}, Players: []Count{}, Reasons: []Count{}, Viewers: []Count{}, Finished: []Count{}, Added: []Added{}}

	plays := store.PlexPlays(from)
	if mon != nil {
		for _, s := range mon.Active() {
			plays = append(plays, storage.PlexPlay{Started: s.StartedAt, Ended: to, User: s.User, Kind: s.Kind, Title: s.Title, Subtitle: s.Subtitle,
				Player: s.Player, Decision: s.Decision, Local: s.Local, DurationMS: s.DurationMS, Reason: s.Reason})
		}
	}
	users, titles, players, reasons := map[string]*Count{}, map[string]*Count{}, map[string]*Count{}, map[string]*Count{}
	tally := func(m map[string]*Count, name string, hours float64) {
		if name == "" {
			return
		}
		c := m[name]
		if c == nil {
			c = &Count{Name: name}
			m[name] = c
		}
		c.N++
		c.Hours += hours
	}
	var transcoded, remote int
	type edge struct {
		t     float64
		delta int
	}
	var edges []edge
	for _, p := range plays {
		length := p.Ended - p.Started
		if p.DurationMS > 0 {
			length = min(length, float64(p.DurationMS)/1000)
		}
		if length < 60 {
			continue
		}
		hours := length / 3600
		st.Plays++
		st.Hours += hours
		tally(users, p.User, hours)
		tally(titles, p.Title, hours)
		tally(players, p.Player, hours)
		if p.Decision == plex.Transcode {
			transcoded++
		}
		if p.Reason != "" {
			tally(reasons, p.Reason, hours)
		}
		if !p.Local {
			remote++
		}
		st.Weekdays[time.Unix(int64(p.Started), 0).Weekday()] += hours
		edges = append(edges, edge{p.Started, 1}, edge{p.Ended, -1})
	}
	if st.Plays > 0 {
		t, r := float64(transcoded)/float64(st.Plays)*100, float64(remote)/float64(st.Plays)*100
		st.Transcoded, st.Remote = &t, &r
	}
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Or(cmp.Compare(a.t, b.t), cmp.Compare(a.delta, b.delta)) })
	n := 0
	for _, e := range edges {
		n += e.delta
		if n > st.Peak {
			st.Peak, st.PeakAt = n, e.t
		}
	}
	st.Users, st.Titles, st.Players, st.Reasons = top(users, 5), top(titles, 5), top(players, 3), top(reasons, 4)

	if mon != nil {
		viewed, err := mon.History(from)
		if err != nil {
			st.History = err.Error()
		}
		viewers, finished := map[string]*Count{}, map[string]*Count{}
		for _, v := range viewed {
			st.Watched++
			tally(viewers, v.User, 0)
			tally(finished, cmp.Or(v.Show, v.Title), 0)
		}
		st.Viewers, st.Finished = top(viewers, 5), top(finished, 5)
		st.Added = added(store, mon.Libraries(), now.AddDate(0, 0, -days))
	}
	return st
}

func top(m map[string]*Count, n int) []Count {
	out := make([]Count, 0, len(m))
	for _, c := range m {
		c.Hours = float64(int(c.Hours*10+0.5)) / 10
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.Hours, a.Hours), b.N-a.N, strings.Compare(a.Name, b.Name))
	})
	return out[:min(n, len(out))]
}

func (st Stats) Line() string {
	if st.Plays == 0 && st.Watched == 0 {
		return ""
	}
	var parts []string
	if st.Plays > 0 {
		parts = append(parts, fmt.Sprintf("%d %s, %.0f hours", st.Plays, plural(st.Plays, "stream"), st.Hours))
	} else {
		parts = append(parts, fmt.Sprintf("%d watched", st.Watched))
	}
	if len(st.Users) > 1 {
		parts = append(parts, "mostly "+st.Users[0].Name)
	}
	if len(st.Titles) > 0 {
		parts = append(parts, "top: "+st.Titles[0].Name)
	}
	if st.Peak > 1 {
		parts = append(parts, fmt.Sprintf("%d at once on %s", st.Peak, time.Unix(int64(st.PeakAt), 0).Format("Mon 15:04")))
	}
	if st.Transcoded != nil && *st.Transcoded >= 1 {
		parts = append(parts, fmt.Sprintf("%.0f%% transcoded", *st.Transcoded))
	}
	var add []string
	for _, a := range st.Added {
		add = append(add, fmt.Sprintf("%d %s", a.Items, a.Label))
	}
	if len(add) > 0 {
		parts = append(parts, "added "+strings.Join(add, ", "))
	}
	return strings.Join(parts, " · ")
}

func plural(n int, w string) string {
	if n == 1 {
		return w
	}
	return w + "s"
}

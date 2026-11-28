package mediacleanup

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"nightjar/internal/arr"
	"nightjar/internal/config"
	"nightjar/internal/discord"
	"nightjar/internal/format"
	"nightjar/internal/logx"
	"nightjar/internal/plex"
	"nightjar/internal/qbittorrent"
	"nightjar/internal/storage"
)

var log = logx.Component("Cleanup")

const (
	Preview = "preview"
	Leaving = "leaving"
	Waiting = "waiting"
	Removed = "removed"
	Failed  = "failed"
)

const maxRemovals = 10

type Torrent struct {
	Hash  string  `json:"hash"`
	Name  string  `json:"name"`
	Ratio float64 `json:"ratio"`
	Size  int64   `json:"size"`

	withFiles bool
}

type Item struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Year      int       `json:"year,omitempty"`
	Library   string    `json:"library"`
	Added     float64   `json:"added"`
	Size      int64     `json:"size"`
	Status    string    `json:"status"`
	Listed    float64   `json:"listed"`
	LeavingAt float64   `json:"leaving_at"`
	Reason    string    `json:"reason,omitempty"`
	Manager   string    `json:"manager"`
	Torrents  []Torrent `json:"torrents"`
	RemovedAt float64   `json:"removed_at,omitempty"`

	guids []string
	files []string
	path  string
}

type Kept struct {
	Key   string  `json:"key"`
	Title string  `json:"title"`
	At    float64 `json:"at"`
}

type state struct {
	Items    map[string]*Item `json:"items"`
	Kept     map[string]Kept  `json:"kept"`
	Scanned  float64          `json:"scanned"`
	Error    string           `json:"error,omitempty"`
	Freed    int64            `json:"freed"`
	Notified map[string]bool  `json:"notified"`
}

const stateKey = "mediacleanup.state"

type Sources struct {
	Plex   *plex.Client
	QB     *qbittorrent.Client
	Sonarr *arr.Client
	Radarr *arr.Client
}

type Manager struct {
	Store   *storage.Store
	Config  func() config.Settings
	Send    discord.Sender
	Connect func(config.Settings) Sources
	Now     func() time.Time
	Record  func(action, target string)

	mu       sync.Mutex
	running  sync.Mutex
	removing map[string]bool
}

var errState = errors.New("the cleanup list could not be read")

func (m *Manager) load() (state, error) {
	st := state{Items: map[string]*Item{}, Kept: map[string]Kept{}, Notified: map[string]bool{}}
	raw, err := m.Store.MetaValue(stateKey)
	if err != nil {
		return st, fmt.Errorf("%w: %v", errState, err)
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			return state{Items: map[string]*Item{}, Kept: map[string]Kept{}, Notified: map[string]bool{}}, fmt.Errorf("%w: %v", errState, err)
		}
	}
	if st.Items == nil {
		st.Items = map[string]*Item{}
	}
	if st.Kept == nil {
		st.Kept = map[string]Kept{}
	}
	if st.Notified == nil {
		st.Notified = map[string]bool{}
	}
	return st, nil
}

func (m *Manager) save(st state) {
	data, _ := json.Marshal(st)
	if err := m.Store.SetMeta(stateKey, string(data)); err != nil {
		log.Warn("Could not save the media cleanup list", "err", err)
	}
}

type View struct {
	Enabled    bool     `json:"enabled"`
	Items      []Item   `json:"items"`
	Kept       []Kept   `json:"kept"`
	Scanned    float64  `json:"scanned"`
	Error      string   `json:"error,omitempty"`
	Freed      int64    `json:"freed"`
	Days       int      `json:"days"`
	NoticeDays int      `json:"notice_days"`
	Ratio      float64  `json:"ratio"`
	RatioDays  int      `json:"ratio_days"`
	Managers   []string `json:"managers"`
	Found      []string `json:"found"`
}

func (m *Manager) View() View {
	m.mu.Lock()
	st, err := m.load()
	m.mu.Unlock()
	if err != nil {
		st.Error = err.Error()
	}
	cfg := m.Config()
	v := View{Enabled: cfg.MediaCleanup, Items: []Item{}, Kept: []Kept{}, Scanned: st.Scanned, Error: st.Error, Freed: st.Freed,
		Days: cfg.MediaCleanupDays, NoticeDays: cfg.MediaCleanupNoticeDays, Ratio: cfg.MediaCleanupRatio, RatioDays: cfg.MediaCleanupRatioDays, Managers: []string{}, Found: []string{}}
	for _, a := range []struct{ kind, name, url, key string }{{"sonarr", "Sonarr", cfg.SonarrURL, cfg.SonarrAPIKey}, {"radarr", "Radarr", cfg.RadarrURL, cfg.RadarrAPIKey}} {
		if a.url != "" && a.key != "" {
			v.Managers = append(v.Managers, a.name)
		} else if f, ok := arr.Discover(a.kind); ok {
			v.Managers = append(v.Managers, a.name)
			v.Found = append(v.Found, a.name+" at "+f.URL+" (from "+f.From+")")
		}
	}
	for _, it := range st.Items {
		v.Items = append(v.Items, *it)
	}
	order := map[string]int{Waiting: 0, Leaving: 1, Preview: 2, Failed: 3, Removed: 4}
	slices.SortFunc(v.Items, func(a, b Item) int {
		return cmp.Or(order[a.Status]-order[b.Status], cmp.Compare(a.LeavingAt, b.LeavingAt), cmp.Compare(b.RemovedAt, a.RemovedAt), strings.Compare(a.Title, b.Title))
	})
	for _, k := range st.Kept {
		v.Kept = append(v.Kept, k)
	}
	slices.SortFunc(v.Kept, func(a, b Kept) int { return strings.Compare(a.Title, b.Title) })
	return v
}

var ErrUnknown = errors.New("that is not on the cleanup list")

func (m *Manager) Keep(key string, keep bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.load()
	if err != nil {
		return err
	}
	if keep {
		it, ok := st.Items[key]
		if !ok {
			return ErrUnknown
		}
		if it.Status == Removed {
			return errors.New("it was already removed")
		}
		if m.removing[key] {
			return errors.New("it is being removed right now")
		}
		st.Kept[key] = Kept{Key: key, Title: it.Title, At: float64(m.Now().Unix())}
		delete(st.Items, key)
	} else {
		if _, ok := st.Kept[key]; !ok {
			return ErrUnknown
		}
		delete(st.Kept, key)
	}
	m.save(st)
	return nil
}

func (m *Manager) Scan(ctx context.Context) error {
	if !m.running.TryLock() {
		return errors.New("a cleanup pass is already running")
	}
	defer m.running.Unlock()
	cfg := m.Config()
	src := m.Connect(cfg)
	now := m.Now()
	t := float64(now.Unix())
	err := m.scan(ctx, cfg, src, t)
	m.mu.Lock()
	defer m.mu.Unlock()
	st, lerr := m.load()
	if lerr != nil {
		log.Warn("Media cleanup pass could not read its list; nothing was saved", "err", lerr)
		return cmp.Or(err, lerr)
	}
	st.Scanned = t
	st.Error = ""
	if err != nil {
		st.Error = err.Error()
		log.Warn("Media cleanup pass failed", "err", err)
	}
	m.save(st)
	return err
}

func (m *Manager) scan(ctx context.Context, cfg config.Settings, src Sources, t float64) error {
	if src.Plex == nil {
		return errors.New("Plex is not connected")
	}
	watched, err := src.Plex.EverWatched()
	if err != nil {
		return fmt.Errorf("could not read Plex's watch history, so nothing was listed: %v", err)
	}
	played := map[string]bool{}
	for _, p := range m.Store.PlexPlays(0) {
		played[strings.ToLower(p.Title)] = true
	}
	libs, err := src.Plex.Sections()
	if err != nil {
		return fmt.Errorf("could not list Plex's libraries: %v", err)
	}
	var found []plex.Item
	for _, lib := range libs {
		if (lib.Type != "movie" && lib.Type != "show") || (len(cfg.MediaCleanupLibraries) > 0 && !slices.ContainsFunc(cfg.MediaCleanupLibraries, func(n string) bool { return strings.EqualFold(n, lib.Title) })) {
			continue
		}
		items, err := src.Plex.Items(lib)
		if err != nil {
			return fmt.Errorf("could not list %s: %v", lib.Title, err)
		}
		found = append(found, items...)
	}

	m.mu.Lock()
	st, err := m.load()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	cutoff := t - float64(cfg.MediaCleanupDays)*86400
	qualifies := map[string]plex.Item{}
	for _, it := range found {
		if it.Watched || watched[it.Key] || played[strings.ToLower(it.Title)] || it.Added == 0 || it.Added > cutoff {
			continue
		}
		if _, kept := st.Kept[it.Key]; kept {
			continue
		}
		qualifies[it.Key] = it
	}

	var newly []*Item
	for key, it := range st.Items {
		if _, still := qualifies[key]; !still && it.Status != Removed {
			delete(st.Items, key)
		}
		if it.Status == Removed && t-it.RemovedAt > 30*86400 {
			delete(st.Items, key)
		}
	}
	notice := float64(cfg.MediaCleanupNoticeDays) * 86400
	for key, p := range qualifies {
		it, ok := st.Items[key]
		if !ok {
			it = &Item{Key: key, Kind: p.Kind, Title: p.Title, Year: p.Year, Library: p.Library, Added: p.Added, Size: p.Size, Status: Preview, Listed: t, Torrents: []Torrent{}}
			st.Items[key] = it
		}
		it.guids, it.files = p.Guids, p.Files
		if len(p.Files) > 0 {
			it.path = p.Files[0]
		}
		if cfg.MediaCleanup && it.Status == Preview {
			it.Status, it.Listed, it.LeavingAt = Leaving, t, t+notice
			newly = append(newly, it)
		}
		if !cfg.MediaCleanup && (it.Status == Leaving || it.Status == Waiting || it.Status == Failed) {
			it.Status, it.LeavingAt, it.Reason = Preview, 0, ""
		}
	}

	var entries = map[string][]arr.Entry{}
	for _, c := range []*arr.Client{src.Sonarr, src.Radarr} {
		if c != nil {
			list, err := c.List(ctx)
			if err != nil {
				return err
			}
			entries[c.Kind] = list
		}
	}
	var torrents []qbittorrent.Torrent
	if src.QB != nil {
		if torrents, err = src.QB.List(); err != nil {
			return fmt.Errorf("could not list qBittorrent's torrents: %v", err)
		}
	}
	unsure := map[string]string{}
	for _, it := range st.Items {
		if it.Status == Removed {
			continue
		}
		it.Manager, it.Torrents = "plex", []Torrent{}
		c := src.Radarr
		if it.Kind == "show" {
			c = src.Sonarr
		}
		var hashes []string
		if c != nil {
			if e, ok := arr.Match(entries[c.Kind], it.guids, it.files); ok {
				it.Manager = c.Kind
				if it.path == "" {
					it.path = e.Path
				}
				if e.Size > 0 && it.Size == 0 {
					it.Size = e.Size
				}
				h, err := c.Downloads(ctx, e.ID)
				if err != nil {
					unsure[it.Key] = fmt.Sprintf("could not read %s's download history (%v); it is tried again on the next pass", c.Name(), err)
					log.Warn("Could not read the download history of "+it.Title, "err", err)
					continue
				}
				hashes = h
			}
		}
		for _, tr := range torrents {
			switch {
			case slices.Contains(hashes, strings.ToLower(tr.Hash)):
				it.Torrents = append(it.Torrents, Torrent{Hash: tr.Hash, Name: tr.Name, Ratio: tr.Ratio, Size: tr.Size, withFiles: true})
			case len(hashes) == 0 && sameTitle(tr.Name, it.Title, it.Year):
				it.Torrents = append(it.Torrents, Torrent{Hash: tr.Hash, Name: tr.Name, Ratio: tr.Ratio, Size: tr.Size, withFiles: holdsOnly(tr, it)})
			}
		}
	}

	if cfg.MediaCleanup && cfg.MediaCleanupDiskFull > 0 {
		for _, it := range st.Items {
			if it.Status != Leaving || it.path == "" {
				continue
			}
			if used, ok := DiskUsed(it.path); ok && used >= float64(cfg.MediaCleanupDiskFull) {
				if soon := it.Listed + 86400; soon < it.LeavingAt {
					it.LeavingAt = soon
				}
				it.Reason = fmt.Sprintf("the disk it is on is %.0f%% full, so it leaves sooner", used)
			}
		}
	}

	var gone []*Item
	if cfg.MediaCleanup {
		giveUp := float64(cfg.MediaCleanupRatioDays) * 86400
		attempts := 0
		for _, it := range sortedDue(st.Items, t) {
			if attempts >= maxRemovals {
				break
			}
			if ctx.Err() != nil {
				break
			}
			if why, ok := unsure[it.Key]; ok {
				it.Reason = why
				continue
			}
			low := slices.IndexFunc(it.Torrents, func(tr Torrent) bool { return tr.Ratio < cfg.MediaCleanupRatio })
			if low >= 0 && t < it.LeavingAt+giveUp {
				tr := it.Torrents[low]
				it.Status = Waiting
				it.Reason = fmt.Sprintf("seeding to ratio %.2f: at %.2f; removed anyway on %s", cfg.MediaCleanupRatio, tr.Ratio, time.Unix(int64(it.LeavingAt+giveUp), 0).Format("Mon 2 Jan"))
				continue
			}
			m.mu.Lock()
			latest, err := m.load()
			_, kept := latest.Kept[it.Key]
			kept = kept || err != nil
			if !kept {
				if m.removing == nil {
					m.removing = map[string]bool{}
				}
				m.removing[it.Key] = true
			}
			m.mu.Unlock()
			if kept {
				continue
			}
			attempts++
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			err = m.remove(rctx, src, it, entries)
			cancel()
			if err != nil {
				it.Status, it.Reason = Failed, err.Error()
				log.Warn("Could not remove "+it.Title, "err", err)
				m.mu.Lock()
				delete(m.removing, it.Key)
				m.mu.Unlock()
				continue
			}
			it.Status, it.Reason, it.RemovedAt = Removed, "", t
			st.Freed += it.Size
			gone = append(gone, it)
			log.Info("Removed " + it.Title + " (never watched)")
			if m.Record != nil {
				m.Record("Removed "+describe(it)+" (never watched), through "+it.Manager, it.Title)
			}
		}
	}

	m.mu.Lock()
	latest, err := m.load()
	if err == nil {
		for key := range latest.Kept {
			delete(st.Items, key)
		}
		st.Kept = latest.Kept
		m.save(st)
	}
	m.removing = nil
	m.mu.Unlock()
	m.announce(newly, gone, cfg)
	return err
}

func sortedDue(items map[string]*Item, t float64) []*Item {
	var due []*Item
	for _, it := range items {
		if (it.Status == Leaving || it.Status == Waiting || it.Status == Failed) && it.LeavingAt > 0 && it.LeavingAt <= t {
			due = append(due, it)
		}
	}
	slices.SortFunc(due, func(a, b *Item) int {
		if strings.Contains(a.Reason, "full") && strings.Contains(b.Reason, "full") {
			return cmp.Compare(b.Size, a.Size)
		}
		return cmp.Compare(a.LeavingAt, b.LeavingAt)
	})
	return due
}

func (m *Manager) remove(ctx context.Context, src Sources, it *Item, entries map[string][]arr.Entry) error {
	var media func() error
	switch it.Manager {
	case "sonarr", "radarr":
		c, name := src.Radarr, "Radarr"
		if it.Manager == "sonarr" {
			c, name = src.Sonarr, "Sonarr"
		}
		if c == nil {
			return fmt.Errorf("%s is not connected", name)
		}
		e, ok := arr.Match(entries[it.Manager], it.guids, it.files)
		if !ok {
			return fmt.Errorf("%s no longer has it", c.Name())
		}
		media = func() error { return c.Delete(ctx, e.ID) }
	case "plex":
		if src.Plex == nil {
			return errors.New("Plex is not connected")
		}
		media = func() error { return src.Plex.DeleteItem(it.Key) }
	default:
		return fmt.Errorf("nothing removes what %q manages", it.Manager)
	}
	if len(it.Torrents) > 0 && src.QB == nil {
		return errors.New("qBittorrent is not connected, so its torrents cannot go first")
	}
	for _, tr := range it.Torrents {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if src.QB.Delete(tr.Hash, tr.withFiles) == nil {
			return fmt.Errorf("qBittorrent did not remove the torrent %s", tr.Name)
		}
	}
	return media()
}

var wordRE = regexp.MustCompile(`[^a-z0-9]+`)

func sameTitle(name, title string, year int) bool {
	n := " " + strings.TrimSpace(wordRE.ReplaceAllString(strings.ToLower(name), " ")) + " "
	t := strings.TrimSpace(wordRE.ReplaceAllString(strings.ToLower(title), " "))
	if len(t) < 4 || !strings.Contains(n, " "+t+" ") {
		return false
	}
	return year == 0 || strings.Contains(n, fmt.Sprintf(" %d ", year))
}

func holdsOnly(tr qbittorrent.Torrent, it *Item) bool {
	content := strings.TrimRight(tr.ContentPath, "/")
	if content == "" || len(it.files) == 0 || it.Size <= 0 || float64(tr.Size) > float64(it.Size)*1.1 {
		return false
	}
	for _, f := range it.files {
		if f != content && !strings.HasPrefix(f, content+"/") {
			return false
		}
	}
	return true
}

func describe(it *Item) string {
	s := it.Title
	if it.Year > 0 {
		s += fmt.Sprintf(" (%d)", it.Year)
	}
	if it.Size > 0 {
		s += " · " + format.Bytes(float64(it.Size))
	}
	return s
}

func (m *Manager) announce(newly, gone []*Item, cfg config.Settings) {
	if m.Send == nil {
		return
	}
	lines := func(list []*Item) string {
		var out []string
		for i, it := range list {
			if i == 12 {
				out = append(out, fmt.Sprintf("and %d more", len(list)-12))
				break
			}
			out = append(out, describe(it))
		}
		return discord.List(out)
	}
	if len(newly) > 0 {
		keys := make([]string, 0, len(newly))
		for _, it := range newly[:min(5, len(newly))] {
			keys = append(keys, it.Key)
		}
		send := discord.About(m.Send, "cleanup:"+strings.Join(keys, ","))
		when := time.Unix(int64(newly[0].LeavingAt), 0).Format("Mon 2 Jan")
		desc := fmt.Sprintf("No one has watched these in the %d days since they were added. They will be removed on %s unless someone starts one, or you mark it Keep on the dashboard's Cleanup page.", cfg.MediaCleanupDays, when)
		send.SendEmbed(fmt.Sprintf("Leaving Plex on %s: %d %s", when, len(newly), noun(len(newly))), desc, discord.Info, []discord.Field{{Name: "Leaving", Value: lines(newly)}}, "Plex")
	}
	if len(gone) > 0 {
		var freed int64
		for _, it := range gone {
			freed += it.Size
		}
		desc := "Never watched, so they were removed with their files"
		if freed > 0 {
			desc += ", freeing " + format.Bytes(float64(freed))
		}
		m.Send.SendEmbed(fmt.Sprintf("Removed from Plex: %d %s", len(gone), noun(len(gone))), desc+".", discord.Info, []discord.Field{{Name: "Removed", Value: lines(gone)}}, "Plex")
	}
}

func noun(n int) string {
	if n == 1 {
		return "title"
	}
	return "titles"
}

func (m *Manager) FirstWait() time.Duration {
	m.mu.Lock()
	st, err := m.load()
	failed := err != nil || st.Error != ""
	m.mu.Unlock()
	if failed {
		return 2 * time.Minute
	}
	return time.Hour
}

func (m *Manager) Loop(stop <-chan struct{}) {
	wait := m.FirstWait()
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		wait = 6 * time.Hour
		if m.Config().PlexMonitor {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			go func() {
				select {
				case <-stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			m.Scan(ctx)
			cancel()
		}
	}
}

var DiskUsed = func(path string) (float64, bool) {
	for p := path; p != "" && p != "."; p = filepath.Dir(p) {
		var fs syscall.Statfs_t
		if syscall.Statfs(p, &fs) == nil {
			total := float64(fs.Blocks) * float64(fs.Bsize)
			if total == 0 {
				return 0, false
			}
			return (1 - float64(fs.Bavail)*float64(fs.Bsize)/total) * 100, true
		}
		if p == "/" {
			break
		}
	}
	return 0, false
}

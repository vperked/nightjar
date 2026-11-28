package ddos

import (
	"cmp"
	"slices"
)

const (
	SYNFlood        = "syn_flood"
	UDPFlood        = "udp_flood"
	ICMPFlood       = "icmp_flood"
	ConnectionFlood = "connection_flood"
	HTTPFlood       = "http_flood"
	Volumetric      = "volumetric"
)

type Method struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	How  string `json:"how"`
	Unit string `json:"unit"`
}

var Methods = []Method{
	{SYNFlood, "SYN flood", "Opens TCP connections and never finishes them, to fill the queue of connections waiting to be accepted so real visitors are turned away.", "per second"},
	{UDPFlood, "UDP flood", "Sprays UDP packets, often at ports nothing listens on, to use up bandwidth and the CPU spent answering them.", "packets/s"},
	{ICMPFlood, "Ping flood", "Sends ping requests faster than they can be answered, to use up bandwidth and CPU.", "pings/s"},
	{ConnectionFlood, "Connection flood", "Opens and holds a great many connections, often from few addresses, until the server runs out of room for more.", "connections"},
	{HTTPFlood, "HTTP flood", "Sends web requests that look ordinary, many times a second, to keep the web server and the apps behind it busy.", "requests/s"},
	{Volumetric, "Volumetric", "Sends more traffic than the line can carry, so everything on it slows or stops.", "of the link"},
}

type Sample struct {
	At           float64
	SynCookies   float64
	ListenDrops  float64
	SynRecv      int
	UDPIn        float64
	UDPNoPorts   float64
	ICMPEchos    float64
	Established  int
	Requests     float64
	RxPackets    float64
	RxBits       float64
	LinkBits     float64
	TopSources   []Source
	MaxPerSource int
}

type Source struct {
	Address     string `json:"address"`
	Established int    `json:"established"`
	SynRecv     int    `json:"syn_recv"`
	Requests    int    `json:"requests"`
	Network     string `json:"network,omitempty"`
	SSH         bool   `json:"ssh,omitempty"`
}

func (s Source) weight() int { return s.Established + s.SynRecv + s.Requests }

type Finding struct {
	Method    string  `json:"method"`
	Value     float64 `json:"value"`
	Threshold float64 `json:"threshold"`
	Normal    float64 `json:"normal"`
	Expected  string  `json:"expected,omitempty"`
}

func Attacking(fs []Finding) bool {
	return slices.ContainsFunc(fs, func(f Finding) bool { return f.Expected == "" })
}

var floors = map[string]float64{
	SYNFlood:        100,
	UDPFlood:        20000,
	ICMPFlood:       1000,
	ConnectionFlood: 3000,
	HTTPFlood:       300,
	Volumetric:      0.9,
}

const times = 10

const learnAfter = 12

type Baselines struct {
	n                                      int
	syn, udp, icmp, estab, requests, rxPkt float64
}

const alpha = 0.02

func ewma(old, v float64, n int) float64 {
	if n == 0 {
		return v
	}
	return old + alpha*(v-old)
}

func (b *Baselines) learn(s Sample) {
	b.syn = ewma(b.syn, s.SynCookies+s.ListenDrops, b.n)
	b.udp = ewma(b.udp, s.UDPIn, b.n)
	b.icmp = ewma(b.icmp, s.ICMPEchos, b.n)
	b.estab = ewma(b.estab, float64(s.Established), b.n)
	b.requests = ewma(b.requests, s.Requests, b.n)
	b.rxPkt = ewma(b.rxPkt, s.RxPackets, b.n)
	b.n++
}

func (b *Baselines) threshold(method string, normal float64) float64 {
	t := floors[method]
	if b.n >= learnAfter {
		t = max(t, normal*times)
	}
	return t
}

func (b *Baselines) Detect(s Sample, busy Busy) []Finding {
	out := b.detect(s)
	for i, f := range out {
		switch {
		case f.Method == Volumetric && busy.Installing != "":
			out[i].Expected = busy.Installing + " is downloading"
		case f.Method == Volumetric && busy.Torrents != "":
			out[i].Expected = busy.Torrents + " is transferring"
		case f.Method == UDPFlood && busy.Torrents != "" && s.UDPNoPorts < 5000:
			out[i].Expected = busy.Torrents + " is transferring (uTP is UDP)"
		}
	}
	return out
}

func (b *Baselines) detect(s Sample) []Finding {
	var out []Finding
	add := func(method string, value, normal float64) {
		if t := b.threshold(method, normal); value >= t {
			out = append(out, Finding{Method: method, Value: value, Threshold: t, Normal: normal})
		}
	}
	syn := s.SynCookies + s.ListenDrops
	if s.SynRecv >= 512 && syn < floors[SYNFlood] {
		out = append(out, Finding{Method: SYNFlood, Value: float64(s.SynRecv), Threshold: 512})
	} else {
		add(SYNFlood, syn, b.syn)
	}
	add(UDPFlood, s.UDPIn, b.udp)
	if s.UDPNoPorts >= 5000 && !slices.ContainsFunc(out, func(f Finding) bool { return f.Method == UDPFlood }) {
		out = append(out, Finding{Method: UDPFlood, Value: s.UDPNoPorts, Threshold: 5000, Normal: 0})
	}
	add(ICMPFlood, s.ICMPEchos, b.icmp)
	if s.MaxPerSource >= 300 {
		out = append(out, Finding{Method: ConnectionFlood, Value: float64(s.MaxPerSource), Threshold: 300})
	} else {
		add(ConnectionFlood, float64(s.Established), b.estab)
	}
	add(HTTPFlood, s.Requests, b.requests)
	if s.LinkBits > 0 && s.RxBits/s.LinkBits >= floors[Volumetric] {
		out = append(out, Finding{Method: Volumetric, Value: s.RxBits / s.LinkBits, Threshold: floors[Volumetric]})
	}
	slices.SortFunc(out, func(a, b Finding) int { return cmp.Compare(order(a.Method), order(b.Method)) })
	return out
}

func order(id string) int {
	return slices.IndexFunc(Methods, func(m Method) bool { return m.ID == id })
}

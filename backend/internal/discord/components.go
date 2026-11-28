package discord

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

const FlagComponentsV2 = 1 << 15

const maxComponentText = 4000

type Component map[string]any

func textDisplay(s string) Component { return Component{"type": 10, "content": s} }

func separator() Component { return Component{"type": 14, "divider": true, "spacing": 1} }

func linkButton(label, link string) Component {
	return Component{"type": 1, "components": []Component{{"type": 2, "style": 5, "label": label, "url": link}}}
}

func details(fields []Field) string {
	var blocks, facts []string
	flush := func() {
		if len(facts) > 0 {
			blocks = append(blocks, strings.Join(facts, "\n"))
			facts = nil
		}
	}
	for _, f := range fields {
		if f.Inline && !strings.Contains(f.Value, "\n") {
			facts = append(facts, "**"+f.Name+":** "+f.Value)
			continue
		}
		flush()
		blocks = append(blocks, "**"+f.Name+"**\n"+f.Value)
	}
	flush()
	return strings.Join(blocks, "\n\n")
}

func Message(title, description string, sev Severity, fields []Field, footer string, origin Origin, at time.Time) map[string]any {
	head := "### " + Truncate(title, 250)
	if description != "" {
		head += "\n" + description
	}
	body := details(tidy(fields))
	small := fmt.Sprintf("-# %s · <t:%d:R>", origin.Footer(footer), at.Unix())
	room := maxComponentText - len([]rune(small)) - 10
	if len([]rune(head))+len([]rune(body)) > room {
		body = Truncate(body, max(0, room-len([]rune(head))-1)) + "…"
		head = Truncate(head, room)
	}
	parts := []Component{textDisplay(head)}
	if strings.TrimSpace(body) != "" {
		parts = append(parts, separator(), textDisplay(body))
	}
	parts = append(parts, textDisplay(small))
	if u, err := url.Parse(origin.DashboardURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		parts = append(parts, linkButton("Open Nightjar", origin.DashboardURL))
	}
	return map[string]any{
		"flags":            FlagComponentsV2,
		"components":       []Component{{"type": 17, "accent_color": sev.Color(), "components": parts}},
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
}

func withComponents(hook string) string {
	u, err := url.Parse(hook)
	if err != nil {
		return hook
	}
	q := u.Query()
	q.Set("with_components", "true")
	u.RawQuery = q.Encode()
	return u.String()
}

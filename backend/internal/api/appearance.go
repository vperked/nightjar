package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const appearanceKey = "dashboard.appearance"

type Appearance struct {
	Style   string `json:"style"`
	Charts  string `json:"charts"`
	Density string `json:"density"`
	CSS     string `json:"css"`
}

var (
	styles    = []string{"matrix", "cards"}
	chartKind = []string{"", "dots", "lines"}
	densities = []string{"comfortable", "compact"}
)

func defaultAppearance() Appearance { return Appearance{Style: "matrix", Density: "comfortable"} }

func (a *Appearance) validate() error {
	a.Style = strings.TrimSpace(a.Style)
	a.Charts = strings.TrimSpace(a.Charts)
	a.Density = strings.TrimSpace(a.Density)
	if a.Style == "" {
		a.Style = "matrix"
	}
	if a.Density == "" {
		a.Density = "comfortable"
	}
	if !slices.Contains(styles, a.Style) {
		return fmt.Errorf("the style must be one of %s", strings.Join(styles, ", "))
	}
	if !slices.Contains(chartKind, a.Charts) {
		return fmt.Errorf("charts must be dots, lines or empty to follow the style")
	}
	if !slices.Contains(densities, a.Density) {
		return fmt.Errorf("the density must be one of %s", strings.Join(densities, ", "))
	}
	a.CSS = strings.TrimSpace(a.CSS)
	if len(a.CSS) > maxCSS {
		return fmt.Errorf("the CSS is longer than %d characters", maxCSS)
	}
	if strings.Contains(strings.ToLower(a.CSS), "</style") {
		return fmt.Errorf("the CSS cannot contain </style")
	}
	return nil
}

func (s *Server) appearance() Appearance {
	a := defaultAppearance()
	if raw := s.cfg.Store.Meta(appearanceKey); raw != "" {
		var stored Appearance
		if json.Unmarshal([]byte(raw), &stored) == nil && stored.validate() == nil {
			a = stored
		}
	}
	return a
}

func (s *Server) publicAppearance(signedIn bool) Appearance {
	a := s.appearance()
	if !signedIn {
		a.CSS = ""
	}
	return a
}

func (s *Server) getAppearance(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"appearance": s.appearance()})
}

func (s *Server) saveAppearance(w http.ResponseWriter, r *http.Request) {
	var a Appearance
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("Expected an appearance"))
		return
	}
	if err := a.validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	data, _ := json.Marshal(a)
	if err := s.cfg.Store.SetMeta(appearanceKey, string(data)); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, errBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"appearance": a})
}

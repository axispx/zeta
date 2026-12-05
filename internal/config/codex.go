// Package config reads and writes ~/.zeta/config.json: providers, models and settings.
package config

import (
	"strings"

	"github.com/axispx/zeta/internal/codex"
)

// CodexPreset is the connectable preset for the ChatGPT Codex backend. Its
// models come from codex discovery rather than models.dev, because the
// backend's catalog is gated per ChatGPT plan.
func CodexPreset(models []codex.Model) Preset {
	defs := make(map[string]ModelDef, len(models))
	for _, m := range models {
		slug := strings.TrimSpace(m.Slug)
		if slug == "" || m.ContextWindow <= 0 {
			continue
		}
		if _, ok := defs[slug]; ok {
			continue
		}
		defs[slug] = ModelDef{
			Name:             strings.TrimSpace(m.Name),
			ContextWindow:    m.ContextWindow,
			ReasoningEfforts: m.Efforts,
			FastTier:         strings.TrimSpace(m.FastTier),
		}
	}
	return Preset{
		ID:      codex.ProviderID,
		Name:    codex.DisplayName,
		BaseURL: codex.BaseURL,
		Models:  defs,
	}
}

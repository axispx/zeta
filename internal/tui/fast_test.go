package tui

import (
	"testing"

	"github.com/axispx/zeta/internal/codex"
	"github.com/axispx/zeta/internal/config"
)

func codexFastModel(t *testing.T, tier string) *Model {
	t.Helper()
	t.Setenv("ZETA_HOME", t.TempDir())
	m := testModel()
	m.session.Cfg = config.Config{
		Active: "openai/gpt-6",
		Providers: map[string]config.Provider{
			"openai": {
				Name:    "OpenAI",
				BaseURL: codex.BaseURL,
				OAuth:   &config.OAuthCredential{AccessToken: "tok", AccountID: "acct"},
				Models:  map[string]config.ModelDef{"gpt-6": {ContextWindow: 272000, FastTier: tier}},
			},
		},
	}
	return m
}

func TestToggleFastWithKnownTier(t *testing.T) {
	m := codexFastModel(t, "priority")
	m.toggleFast()
	if !m.session.Cfg.ActiveFast() {
		t.Fatal("fast should be on")
	}
	m.toggleFast()
	if m.session.Cfg.ActiveFast() {
		t.Fatal("fast should be off")
	}
}

func TestToggleFastWithoutTier(t *testing.T) {
	m := codexFastModel(t, "")
	m.toggleFast()
	if m.session.Cfg.ActiveFast() {
		t.Fatal("a model without a tier must stay off")
	}
}

func TestToggleFastNonCodexWithoutTier(t *testing.T) {
	m := testModel()
	m.session.Cfg = config.Config{
		Active: "x/y",
		Providers: map[string]config.Provider{
			"x": {BaseURL: "https://api.example.com/v1", Models: map[string]config.ModelDef{"y": {ContextWindow: 1}}},
		},
	}
	m.toggleFast()
	if m.session.Cfg.ActiveFast() {
		t.Fatal("fast must stay off")
	}
}

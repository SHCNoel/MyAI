package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Config wird als config.json neben der .exe gespeichert und kann dort geändert werden.
type Config struct {
	TextAnbieter           string  `json:"text_anbieter"`
	ClaudeModell           string  `json:"claude_modell"`
	OllamaURL              string  `json:"ollama_url"`
	OllamaModell           string  `json:"ollama_modell"`
	LLM7Modell             string  `json:"llm7_modell"`
	BildAnbieter           string  `json:"bild_anbieter"`
	SDWebUIURL             string  `json:"sdwebui_url"`
	PollinationsBildModell string  `json:"pollinations_bild_modell"`
	StimmenAnbieter        string  `json:"stimmen_anbieter"`
	FishStimme             string  `json:"fish_stimme"`
	FishModell             string  `json:"fish_modell"`
	Stimme                 string  `json:"stimme"`
	SprechTempo            string  `json:"sprech_tempo"`
	AusgabeOrdner          string  `json:"ausgabe_ordner"`
	KIOrdner               string  `json:"ki_ordner"`
	DazulernenAus          bool    `json:"dazulernen_aus"`
	AutoMusikAus           bool    `json:"auto_musik_aus"`
	CodeKontrolleAus       bool    `json:"code_kontrolle_aus"`
	FPS                    int     `json:"fps"`
	UntertitelEinbrennen   bool    `json:"untertitel_einbrennen"`
	MusikLautstaerke       float64 `json:"musik_lautstaerke"`
	Hinweis                string  `json:"_hinweis"`
}

var (
	cfg       Config
	appDir    string
	claudeKey string
	fishKey   string
	pollKey   string
)

func standardConfig() Config {
	return Config{
		TextAnbieter:           "auto",
		ClaudeModell:           "claude-sonnet-5-5",
		OllamaURL:              "http://127.0.0.1:11435",
		OllamaModell:           "qwen3:8b",
		LLM7Modell:             "gpt-4.1-nano-2025-04-14",
		BildAnbieter:           "auto",
		SDWebUIURL:             "http://127.0.0.1:7860",
		PollinationsBildModell: "flux",
		StimmenAnbieter:        "auto",
		FishModell:             "s2.1-pro",
		Stimme:                 "de_DE-thorsten-high",
		SprechTempo:            "+5%",
		FPS:                    30,
		UntertitelEinbrennen:   true,
		MusikLautstaerke:       0.12,
		Hinweis: "text_anbieter: auto/claude/ollama/llm7/pollinations | bild_anbieter: auto/sdwebui/pollinations | " +
			"Stimmen: de-CH-JanNeural, de-CH-LeniNeural, de-DE-ConradNeural, de-DE-KatjaNeural, en-US-GuyNeural",
	}
}

func ladeConfig() {
	exe, err := os.Executable()
	if err == nil {
		if echt, e := filepath.EvalSymlinks(exe); e == nil {
			exe = echt
		}
		appDir = filepath.Dir(exe)
	} else {
		appDir, _ = os.Getwd()
	}
	if d := os.Getenv("KISTUDIO_DIR"); d != "" {
		appDir = d
	}

	cfg = standardConfig()
	pfad := filepath.Join(appDir, "config.json")
	if data, err := os.ReadFile(pfad); err == nil {
		_ = json.Unmarshal(data, &cfg)
		if cfg.FPS <= 0 {
			cfg.FPS = 30
		}
	} else {
		data, _ := json.MarshalIndent(cfg, "", "  ")
		_ = os.WriteFile(pfad, data, 0o644)
	}

	if data, err := os.ReadFile(filepath.Join(appDir, "claude_key.txt")); err == nil {
		claudeKey = strings.TrimSpace(string(data))
	}
	if claudeKey == "" {
		claudeKey = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
	}
	if data, err := os.ReadFile(filepath.Join(appDir, "fish_key.txt")); err == nil {
		fishKey = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile(filepath.Join(appDir, "pollinations_key.txt")); err == nil {
		pollKey = strings.TrimSpace(string(data))
	}
	if cfg.LLM7Modell == "" {
		cfg.LLM7Modell = "gpt-4.1-nano-2025-04-14"
	}
	if !strings.Contains(cfg.Stimme, "_") { // alte Microsoft-Stimme -> eigene lokale Stimme
		cfg.Stimme = "de_DE-thorsten-high"
	}
	cfg.TextAnbieter, cfg.StimmenAnbieter = "lokal", "lokal"
	if cfg.BildAnbieter == "pollinations" {
		cfg.BildAnbieter = "auto"
	}
	if cfg.StimmenAnbieter == "" {
		cfg.StimmenAnbieter = "auto"
	}
	if cfg.FishModell == "" {
		cfg.FishModell = "s2.1-pro"
	}

	for _, o := range []string{"ausgabe", "musik"} {
		_ = os.MkdirAll(filepath.Join(appDir, o), 0o755)
	}
}

func ausgabeDir() string {
	if cfg.AusgabeOrdner != "" {
		_ = os.MkdirAll(cfg.AusgabeOrdner, 0o755)
		return cfg.AusgabeOrdner
	}
	return filepath.Join(appDir, "ausgabe")
}
func musikDir() string { return filepath.Join(appDir, "musik") }

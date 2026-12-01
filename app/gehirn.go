package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

var letzterAnbieter string

var anbieterNamen = map[string]string{
	"claude":       "Claude (API)",
	"ollama":       "Ollama (lokal)",
	"llm7":         "LLM7 (gratis)",
	"pollinations": "Pollinations",
}

func anbieterClaude(msgs []Msg, system string, maxTok int) (string, error) {
	if claudeKey == "" {
		return "", errors.New("kein Claude-Key (claude_key.txt fehlt)")
	}
	a, err := httpAnfrage("POST", "https://api.anthropic.com/v1/messages",
		map[string]string{"x-api-key": claudeKey, "anthropic-version": "2023-06-01"},
		map[string]any{"model": cfg.ClaudeModell, "max_tokens": maxTok, "system": system, "messages": msgs},
		6*time.Minute)
	if err != nil {
		return "", err
	}
	if a.Status != 200 {
		return "", fmt.Errorf("Claude-Fehler %d: %s", a.Status, kurz(string(a.Daten), 300))
	}
	var r struct {
		Content []struct {
			Type string
			Text string
		}
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, b := range r.Content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String(), nil
}

func ollamaLaeuft() bool {
	a, err := httpAnfrage("GET", cfg.OllamaURL+"/api/tags", nil, nil, 2*time.Second)
	return err == nil && a.Status == 200
}

var denkTeil = regexp.MustCompile(`(?s)<think>.*?</think>`)

func anbieterOllama(msgs []Msg, system string, maxTok int) (string, error) {
	alle := append([]Msg{{"system", system}}, msgs...)
	a, err := httpAnfrage("POST", cfg.OllamaURL+"/api/chat", nil,
		map[string]any{"model": cfg.OllamaModell, "messages": alle, "stream": false, "think": false,
			"options": map[string]any{"num_predict": maxTok, "num_ctx": 8192}},
		15*time.Minute)
	if err != nil {
		return "", err
	}
	if a.Status != 200 {
		return "", fmt.Errorf("Ollama-Fehler %d: %s", a.Status, kurz(string(a.Daten), 300))
	}
	var r struct{ Message struct{ Content string } }
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return "", err
	}
	return strings.TrimSpace(denkTeil.ReplaceAllString(r.Message.Content, "")), nil
}

func chatAntwortLesen(daten []byte) (string, error) {
	var r struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := json.Unmarshal(daten, &r); err != nil {
		return "", err
	}
	if len(r.Choices) == 0 || strings.TrimSpace(r.Choices[0].Message.Content) == "" {
		return "", errors.New("leere Antwort")
	}
	return denkTeil.ReplaceAllString(r.Choices[0].Message.Content, ""), nil
}

func llm7Basis() string {
	if u := os.Getenv("KISTUDIO_LLM7_URL"); u != "" {
		return u
	}
	return "https://api.llm7.io"
}

// LLM7: gratis, ohne Konto und ohne Key (ca. 30 Anfragen pro Minute)
func anbieterLLM7(msgs []Msg, system string, maxTok int) (string, error) {
	alle := append([]Msg{{"system", system}}, msgs...)
	var modelle []string
	for _, m := range []string{cfg.LLM7Modell, "gpt-4.1-nano-2025-04-14", "default", "fast"} {
		if m != "" && !slices.Contains(modelle, m) {
			modelle = append(modelle, m)
		}
	}
	var letzter error
	for _, m := range modelle {
		for versuch := 0; versuch < 3; versuch++ {
			a, err := httpAnfrage("POST", llm7Basis()+"/v1/chat/completions",
				map[string]string{"Authorization": "Bearer unused"},
				map[string]any{"model": m, "messages": alle, "max_tokens": maxTok}, 5*time.Minute)
			if err != nil {
				return "", err
			}
			if a.Status == 429 || a.Status >= 500 {
				letzter = fmt.Errorf("LLM7 ausgelastet (HTTP %d)", a.Status)
				time.Sleep(time.Duration(4+versuch*6) * time.Second)
				continue
			}
			if a.Status != 200 {
				letzter = fmt.Errorf("LLM7 HTTP %d: %s", a.Status, kurz(string(a.Daten), 200))
				break // nächstes Modell
			}
			return chatAntwortLesen(a.Daten)
		}
	}
	return "", letzter
}

// Pollinations: mit Key über die neue Schnittstelle, sonst über die alten Gratis-Adressen
func anbieterPollinations(msgs []Msg, system string, maxTok int) (string, error) {
	alle := append([]Msg{{"system", system}}, msgs...)
	if pollKey != "" {
		a, err := httpAnfrage("POST", "https://gen.pollinations.ai/v1/chat/completions",
			map[string]string{"Authorization": "Bearer " + pollKey},
			map[string]any{"model": "openai", "messages": alle}, 5*time.Minute)
		if err != nil {
			return "", err
		}
		if a.Status != 200 {
			return "", fmt.Errorf("Pollinations HTTP %d: %s", a.Status, kurz(string(a.Daten), 200))
		}
		return chatAntwortLesen(a.Daten)
	}
	var fehler []string
	if a, err := httpAnfrage("POST", "https://text.pollinations.ai/openai", nil,
		map[string]any{"model": "openai", "messages": alle}, 5*time.Minute); err == nil {
		if a.Status == 200 {
			if t, err := chatAntwortLesen(a.Daten); err == nil {
				return t, nil
			}
		}
		fehler = append(fehler, fmt.Sprintf("HTTP %d", a.Status))
	} else {
		fehler = append(fehler, kurzerFehler(err))
	}
	// einfache GET-Variante (nur für kurze Anfragen)
	var sb strings.Builder
	sb.WriteString(system + "\n\n")
	for _, m := range msgs {
		sb.WriteString(m.Role + ": " + m.Content + "\n\n")
	}
	p := []rune(sb.String())
	if len(p) > 1800 {
		p = p[len(p)-1800:]
	}
	for _, basis := range []string{"https://text.pollinations.ai/", "https://gen.pollinations.ai/text/"} {
		a, err := httpAnfrage("GET", basis+url.PathEscape(string(p)), nil, nil, 5*time.Minute)
		if err == nil && a.Status == 200 && len(strings.TrimSpace(string(a.Daten))) > 0 && !strings.HasPrefix(strings.TrimSpace(string(a.Daten)), "{\"error") {
			return string(a.Daten), nil
		}
		if err != nil {
			fehler = append(fehler, kurzerFehler(err))
		} else {
			fehler = append(fehler, fmt.Sprintf("HTTP %d", a.Status))
		}
	}
	return "", errors.New("Pollinations: " + strings.Join(fehler, ", "))
}

func reihenfolge() []string {
	if cfg.TextAnbieter != "auto" && cfg.TextAnbieter != "" {
		return []string{cfg.TextAnbieter}
	}
	var r []string
	if claudeKey != "" {
		r = append(r, "claude")
	}
	if ollamaLaeuft() {
		r = append(r, "ollama")
	}
	if pollKey != "" {
		return append(r, "pollinations", "llm7")
	}
	return append(r, "llm7", "pollinations")
}

// frage stellt eine Frage an das beste verfügbare Gehirn.
func frage(msgs []Msg, system string, maxTok int) (string, error) {
	if system == "" {
		system = "Du bist ein hilfreicher Assistent. Antworte auf Deutsch."
	}
	var fehler []string
	for _, name := range reihenfolge() {
		var txt string
		var err error
		switch name {
		case "claude":
			txt, err = anbieterClaude(msgs, system, maxTok)
		case "ollama":
			txt, err = anbieterOllama(msgs, system, maxTok)
		case "llm7":
			txt, err = anbieterLLM7(msgs, system, maxTok)
		case "pollinations":
			txt, err = anbieterPollinations(msgs, system, maxTok)
		default:
			err = errors.New("unbekannter Anbieter")
		}
		if err == nil && strings.TrimSpace(txt) != "" {
			letzterAnbieter = name
			return strings.TrimSpace(txt), nil
		}
		if err == nil {
			err = errors.New("leere Antwort")
		}
		fehler = append(fehler, anbieterNamen[name]+": "+kurzerFehler(err))
	}
	return "", errors.New("Kein KI-Gehirn erreichbar:\n  " + strings.Join(fehler, "\n  ") +
		"\n\nTipp: In den Einstellungen „Gratis-Gehirn auf deinem PC installieren“ klicken – dann läuft alles ohne Internet-Dienste und ohne Limit.")
}

func frageText(text, system string, maxTok int) (string, error) {
	return frage([]Msg{{"user", text}}, system, maxTok)
}

func jsonAusText(text string, ziel any) error {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "```json", ""), "```", "")
	a, b := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if a < 0 || b <= a {
		return errors.New("keine JSON-Antwort erhalten")
	}
	return json.Unmarshal([]byte(text[a:b+1]), ziel)
}

// ---------------- Spezial-Aufgaben ----------------

type Szene struct {
	Text string `json:"text"`
	Bild string `json:"bild"`
}

type Script struct {
	Titel    string  `json:"titel"`
	Bildstil string  `json:"bildstil"`
	Szenen   []Szene `json:"szenen"`
}

const videoSystem = "Du bist ein Top-YouTube- und TikTok-Scriptautor und Regisseur. " +
	"Du schreibst fesselnde, faktenrichtige Scripts mit starkem Hook und klarem Spannungsbogen " +
	"und gibst für jede Szene einen bildstarken Bild-Prompt für einen KI-Bildgenerator. " +
	"Du antwortest immer nur mit gültigem JSON."

func videoScript(thema string, sekunden int, stil, sprache, fakten string) (Script, error) {
	n := int(math.Max(3, math.Min(24, math.Round(float64(sekunden)/7))))
	prompt := fmt.Sprintf(`Schreibe ein Video-Script über: %s

Länge: ca. %d Sekunden gesprochen (ca. %d Wörter), genau %d Szenen.
Stil: %s. Sprache des gesprochenen Texts: %s.

Antworte NUR mit JSON in genau diesem Format:
{
  "titel": "Kurzer, klickstarker Titel",
  "bildstil": "one shared English visual style for all images, e.g. 'cinematic photo, dramatic lighting, 35mm'",
  "szenen": [
    {"text": "Gesprochener Text (1-3 Sätze)", "bild": "very detailed English image prompt describing exactly what is seen"}
  ]
}

Regeln:
- Erster Satz = starker Hook, der neugierig macht.
- Bild-Prompts auf Englisch, konkret und visuell (Motiv, Umgebung, Licht, Kamerawinkel), KEINE Schrift im Bild.
- Letzte Szene: kurzer, runder Abschluss.
- Zahlen und Abkürzungen im gesprochenen Text ausschreiben.`, thema, sekunden, int(float64(sekunden)*2.3), n, stil, sprache)
	system := baueSystem(videoSystem, thema, fakten)

	var letzter error
	for v := 0; v < 3; v++ {
		txt, err := frageText(prompt, system, 6000)
		if err != nil {
			return Script{}, err
		}
		var s Script
		if err := jsonAusText(txt, &s); err != nil {
			letzter = err
			continue
		}
		var gut []Szene
		for _, sz := range s.Szenen {
			if strings.TrimSpace(sz.Text) != "" && strings.TrimSpace(sz.Bild) != "" {
				gut = append(gut, sz)
			}
		}
		if len(gut) == 0 {
			letzter = errors.New("keine Szenen")
			continue
		}
		s.Szenen = gut
		if s.Titel == "" {
			s.Titel = thema
		}
		if s.Bildstil == "" {
			s.Bildstil = "cinematic, highly detailed, dramatic lighting"
		}
		return s, nil
	}
	return Script{}, fmt.Errorf("das Gehirn hat kein brauchbares Script geliefert (%v) – nochmal versuchen", letzter)
}

func bildPromptVerbessern(beschreibung string) string {
	txt, err := frageText("Mach daraus einen einzigen, sehr detaillierten englischen Prompt für einen KI-Bildgenerator "+
		"(Motiv, Stil, Licht, Kamera, Details). Antworte NUR mit dem Prompt, ohne Anführungszeichen:\n\n"+beschreibung,
		"Du bist ein Experte für KI-Bild-Prompts.", 400)
	if err != nil {
		return beschreibung
	}
	zeile := strings.Trim(strings.TrimSpace(strings.SplitN(txt, "\n", 2)[0]), `"`)
	if zeile == "" {
		return beschreibung
	}
	return kurz(zeile, 900)
}

const persona = "Du bist das Gehirn von „KI-Studio“, einer persönlichen KI-App auf dem PC des Nutzers. " +
	"Du hast ein Gedächtnis (du merkst dir Wichtiges über den Nutzer), einen Wissensspeicher (Dateien, Links und Recherchen, die er dir gezeigt hat) " +
	"und kannst im Internet recherchieren – die App macht das automatisch für dich und gibt dir die Ergebnisse unten mit. " +
	"Du antwortest auf Deutsch (ausser der Nutzer schreibt anders), locker, klar und direkt. Der Nutzer schreibt oft Schweizerdeutsch und mit Tippfehlern – versteh, was er meint. " +
	"Sei ehrlich: Wenn du etwas nicht weisst oder dir unsicher bist, sag es, statt etwas zu erfinden. Erfinde nie Quellen. "

const codeSystem = persona + "Du bist ausserdem ein Weltklasse-Programmierer (Python, JavaScript, Roblox Luau, C#, Go u.v.m.). " +
	"Du schreibst sauberen, vollständigen, sofort lauffähigen Code ohne Platzhalter oder '...'. " +
	"Bei Roblox: Server-Logik serverseitig, RemoteEvents immer validieren, moderne APIs (task.wait, task.spawn, GetPropertyChangedSignal), keine veralteten Funktionen. " +
	"Antworte so: 1-3 Sätze Erklärung, dann der KOMPLETTE Code in genau EINEM Codeblock mit Sprachangabe, danach kurz, wo man den Code einfügt."

const scriptSystem = persona + "Du bist ausserdem ein kreativer Profi-Autor für YouTube-Videos, TikToks, Geschichten und Präsentationen. " +
	"Du schreibst packend, mit starkem Einstieg und klarer Struktur. Nutze Markdown-Überschriften, wenn es hilft."

const chatSystem = persona + "Halte Antworten so kurz wie möglich und so lang wie nötig. Nutze Listen nur, wenn sie wirklich helfen."

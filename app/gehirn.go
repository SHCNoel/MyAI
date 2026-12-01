package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

var letzterAnbieter = "lokal"

var anbieterNamen = map[string]string{"lokal": "Eigenes Gehirn (lokal)"}

var denkTeil = regexp.MustCompile(`(?s)<think>.*?</think>`)

// denkFilter entfernt <think>…</think> auch beim Live-Mitschreiben.
type denkFilter struct {
	roh strings.Builder
}

func (d *denkFilter) sauber() string {
	t := d.roh.String()
	t = denkTeil.ReplaceAllString(t, "")
	if i := strings.Index(t, "<think>"); i >= 0 { // noch offen
		t = t[:i]
	}
	return strings.TrimLeft(t, "\n ")
}

// frageStream fragt das lokale Gehirn und meldet den Text live (teil wird mit dem bisherigen Gesamttext aufgerufen).
func frageStream(msgs []Msg, system string, maxTok int, teil func(string)) (string, error) {
	if system == "" {
		system = chatSystem
	}
	if err := ollamaStarten(); err != nil {
		return "", err
	}
	alle := append([]Msg{{"system", system}}, msgs...)
	body, _ := json.Marshal(map[string]any{"model": cfg.OllamaModell, "messages": alle, "stream": true, "think": false,
		"options": map[string]any{"num_predict": maxTok, "num_ctx": 8192, "temperature": 0.6}})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", ollamaURL()+"/api/chat", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("Gehirn nicht erreichbar: %s", kurzerFehler(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		d, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(d), "not found") {
			return "", errors.New("das KI-Modell fehlt noch – bitte „Einrichtung“ starten")
		}
		return "", fmt.Errorf("Gehirn-Fehler %d: %s", resp.StatusCode, kurz(string(d), 200))
	}
	var f denkFilter
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	letztes := time.Time{}
	for sc.Scan() {
		var z struct {
			Message struct{ Content string }
			Done    bool
			Error   string
		}
		if json.Unmarshal(sc.Bytes(), &z) != nil {
			continue
		}
		if z.Error != "" {
			return "", errors.New("Gehirn: " + z.Error)
		}
		f.roh.WriteString(z.Message.Content)
		if teil != nil && time.Since(letztes) > 120*time.Millisecond {
			letztes = time.Now()
			teil(f.sauber())
		}
		if z.Done {
			break
		}
	}
	txt := strings.TrimSpace(f.sauber())
	if txt == "" {
		return "", errors.New("das Gehirn hat leer geantwortet – nochmal versuchen")
	}
	if teil != nil {
		teil(txt)
	}
	letzterAnbieter = "lokal"
	return txt, nil
}

// frageJSON fragt das Gehirn und zwingt die Antwort in ein festes JSON-Schema (zuverlässig auch bei kleinen Modellen).
func frageJSON(msgs []Msg, system string, schema map[string]any, maxTok int, ziel any) error {
	if err := ollamaStarten(); err != nil {
		return err
	}
	alle := append([]Msg{{"system", system}}, msgs...)
	a, err := httpAnfrage("POST", ollamaURL()+"/api/chat", nil, map[string]any{"model": cfg.OllamaModell, "messages": alle, "stream": false,
		"think": false, "format": schema, "options": map[string]any{"num_predict": maxTok, "num_ctx": 8192, "temperature": 0.4}}, 15*time.Minute)
	if err != nil {
		return fmt.Errorf("Gehirn nicht erreichbar: %s", kurzerFehler(err))
	}
	if a.Status != 200 {
		return fmt.Errorf("Gehirn-Fehler %d: %s", a.Status, kurz(string(a.Daten), 200))
	}
	var r struct{ Message struct{ Content string } }
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return err
	}
	txt := strings.TrimSpace(denkTeil.ReplaceAllString(r.Message.Content, ""))
	if json.Unmarshal([]byte(txt), ziel) == nil {
		return nil
	}
	return jsonAusText(txt, ziel)
}

func schemaObjekt(felder map[string]any, pflicht ...string) map[string]any {
	return map[string]any{"type": "object", "properties": felder, "required": pflicht}
}

var (
	sText  = map[string]any{"type": "string"}
	sBool  = map[string]any{"type": "boolean"}
	sListe = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
)

// frage stellt eine Frage an das lokale Gehirn (ohne Live-Anzeige).
func frage(msgs []Msg, system string, maxTok int) (string, error) {
	return frageStream(msgs, system, maxTok, nil)
}

func reihenfolge() []string { return []string{"lokal"} }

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

	schema := schemaObjekt(map[string]any{
		"titel":    sText,
		"bildstil": sText,
		"szenen":   map[string]any{"type": "array", "items": schemaObjekt(map[string]any{"text": sText, "bild": sText}, "text", "bild")},
	}, "titel", "bildstil", "szenen")
	var letzter error
	for v := 0; v < 3; v++ {
		var s Script
		if err := frageJSON([]Msg{{"user", prompt}}, system, schema, 6000, &s); err != nil {
			letzter = err
			if strings.Contains(err.Error(), "nicht erreichbar") || strings.Contains(err.Error(), "eingerichtet") {
				return Script{}, err
			}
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
	var r struct{ Prompt string }
	err := frageJSON([]Msg{{"user", "Bildwunsch: " + beschreibung + "\n\nSchreib daraus einen Prompt für einen KI-Bildgenerator: auf ENGLISCH, " +
		"höchstens 40 Wörter, kommagetrennte Stichworte (Motiv, Umgebung, Licht, Stil, Kamera), z.B. \"red fox in snowy forest, golden hour light, photorealistic, 85mm, detailed fur\"."}},
		"Du bist ein Experte für KI-Bild-Prompts.", schemaObjekt(map[string]any{"prompt": sText}, "prompt"), 200, &r)
	p := strings.TrimSpace(strings.Trim(r.Prompt, `"`))
	if err != nil || p == "" {
		return beschreibung
	}
	return kurz(p, 400)
}

const persona = "Du bist „MyAI“, die eigene KI des Nutzers. Du läufst komplett lokal auf seinem PC – ohne fremde KI-Dienste. " +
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

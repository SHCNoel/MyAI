package main

// Gedächtnis: Erinnerungen über den Nutzer + Wissensspeicher (Dateien, Links, Recherchen, gute Beispiele).

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Erinnerung struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Art  string `json:"art"` // ich, vorliebe, projekt, korrektur, sonstiges
	Zeit int64  `json:"zeit"`
}

type WissensDok struct {
	ID     string `json:"id"`
	Titel  string `json:"titel"`
	Quelle string `json:"quelle"` // URL oder Dateiname
	Art    string `json:"art"`    // datei, text, link, recherche, beispiel
	Zeit   int64  `json:"zeit"`
	Text   string `json:"text,omitempty"`
}

type wissensStueck struct {
	dok   *WissensDok
	text  string
	tf    map[string]int
	laeng int
}

var (
	gedMu        sync.Mutex
	erinnerungen []Erinnerung
	wissen       []*WissensDok
	stuecke      []wissensStueck
	dfIndex      = map[string]int{}
)

func gedDir() string {
	d := filepath.Join(appDir, "gedaechtnis")
	_ = os.MkdirAll(filepath.Join(d, "wissen"), 0o755)
	return d
}

// ---------------- Wörter zerlegen (für die Suche) ----------------

var stopwoerter = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`und oder aber der die das den dem des ein eine einer eines einem einen ist sind war waren bin bist hat haben habe
		ich du er sie es wir ihr mich dich sich mir dir uns euch mein dein sein ihr unser nicht kein keine auch noch nur schon sehr mit von für fur zu zum zur
		auf aus bei nach über unter vor in im an am als wie was wer wo wann warum welche welcher welches dass weil wenn dann so man kann könnte soll will
		mal bitte danke ja nein hier dort dies diese dieser dieses alle alles etwas viel mehr gibt geht machen mach macht wird werden wurde
		the and or of to in is are was were be for on with as by at this that it from an a you your i my we our can how what why which`) {
		stopwoerter[w] = true
	}
}

func stamm(w string) string {
	for _, e := range []string{"ungen", "ung", "heit", "keit", "en", "er", "es", "em", "e", "s", "n"} {
		if strings.HasSuffix(w, e) && len([]rune(w))-len([]rune(e)) >= 4 {
			return strings.TrimSuffix(w, e)
		}
	}
	return w
}

func woerter(text string) []string {
	var r []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) }) {
		if len([]rune(w)) < 3 || stopwoerter[w] {
			continue
		}
		r = append(r, stamm(w))
	}
	return r
}

func zaehle(text string) (map[string]int, int) {
	tf := map[string]int{}
	ws := woerter(text)
	for _, w := range ws {
		tf[w]++
	}
	return tf, len(ws)
}

// ---------------- Laden & Speichern ----------------

func gedaechtnisLaden() {
	gedMu.Lock()
	defer gedMu.Unlock()
	erinnerungen, wissen, stuecke, dfIndex = nil, nil, nil, map[string]int{}
	if d, err := os.ReadFile(filepath.Join(gedDir(), "erinnerungen.json")); err == nil {
		_ = json.Unmarshal(d, &erinnerungen)
	}
	dateien, _ := os.ReadDir(filepath.Join(gedDir(), "wissen"))
	for _, f := range dateien {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		d, err := os.ReadFile(filepath.Join(gedDir(), "wissen", f.Name()))
		if err != nil {
			continue
		}
		var w WissensDok
		if json.Unmarshal(d, &w) == nil && w.ID != "" {
			wissen = append(wissen, &w)
			indexieren(&w)
		}
	}
	sort.Slice(wissen, func(i, j int) bool { return wissen[i].Zeit > wissen[j].Zeit })
}

func erinnerungenSpeichern() {
	d, _ := json.MarshalIndent(erinnerungen, "", "  ")
	_ = os.WriteFile(filepath.Join(gedDir(), "erinnerungen.json"), d, 0o644)
}

// indexieren zerlegt ein Dokument in Abschnitte (~900 Zeichen) für die Suche.
func indexieren(w *WissensDok) {
	absaetze := strings.Split(w.Text, "\n")
	var akt strings.Builder
	fertig := func() {
		t := strings.TrimSpace(akt.String())
		akt.Reset()
		if t == "" {
			return
		}
		tf, n := zaehle(w.Titel + " " + t)
		for k := range tf {
			dfIndex[k]++
		}
		stuecke = append(stuecke, wissensStueck{w, t, tf, n})
	}
	for _, a := range absaetze {
		if akt.Len()+len(a) > 900 && akt.Len() > 0 {
			fertig()
		}
		for len(a) > 1200 { // sehr lange Zeilen (z.B. Code) aufteilen
			akt.WriteString(a[:1000])
			fertig()
			a = a[1000:]
		}
		akt.WriteString(a + "\n")
	}
	fertig()
}

func neuIndexieren() {
	stuecke, dfIndex = nil, map[string]int{}
	for _, w := range wissen {
		indexieren(w)
	}
}

// ---------------- Erinnerungen ----------------

func aehnlich(a, b string) float64 {
	ta, _ := zaehle(a)
	tb, _ := zaehle(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	gemeinsam := 0
	for k := range ta {
		if tb[k] > 0 {
			gemeinsam++
		}
	}
	return float64(gemeinsam) / float64(len(ta)+len(tb)-gemeinsam)
}

// erinnerungMerken speichert eine Erinnerung (ersetzt sehr ähnliche ältere).
func erinnerungMerken(text, art string) Erinnerung {
	text = strings.TrimSpace(text)
	gedMu.Lock()
	defer gedMu.Unlock()
	e := Erinnerung{zufallsHex(6), kurz(text, 500), art, time.Now().UnixMilli()}
	for i, alt := range erinnerungen {
		if strings.EqualFold(alt.Text, text) || aehnlich(alt.Text, text) > 0.7 {
			e.ID = alt.ID
			erinnerungen[i] = e
			erinnerungenSpeichern()
			return e
		}
	}
	erinnerungen = append(erinnerungen, e)
	erinnerungenSpeichern()
	return e
}

func erinnerungLoeschen(id string) bool {
	gedMu.Lock()
	defer gedMu.Unlock()
	for i, e := range erinnerungen {
		if e.ID == id {
			erinnerungen = append(erinnerungen[:i], erinnerungen[i+1:]...)
			erinnerungenSpeichern()
			return true
		}
	}
	return false
}

func alleErinnerungen() []Erinnerung {
	gedMu.Lock()
	defer gedMu.Unlock()
	return append([]Erinnerung(nil), erinnerungen...)
}

func erinnerungenSeit(ms int64) []Erinnerung {
	var r []Erinnerung
	for _, e := range alleErinnerungen() {
		if e.Zeit > ms {
			r = append(r, e)
		}
	}
	return r
}

// relevanteErinnerungen: bei wenigen alle, sonst die passendsten + die neuesten.
func relevanteErinnerungen(frage string, max int) []Erinnerung {
	alle := alleErinnerungen()
	if len(alle) <= max {
		return alle
	}
	tf, _ := zaehle(frage)
	type wert struct {
		e Erinnerung
		p float64
	}
	var w []wert
	for i, e := range alle {
		p := float64(i) / float64(len(alle)) * 0.5 // neuere etwas bevorzugen
		et, _ := zaehle(e.Text)
		for k := range tf {
			if et[k] > 0 {
				p += 2
			}
		}
		if e.Art == "vorliebe" || e.Art == "korrektur" {
			p += 1
		}
		w = append(w, wert{e, p})
	}
	sort.Slice(w, func(i, j int) bool { return w[i].p > w[j].p })
	var r []Erinnerung
	for _, x := range w[:max] {
		r = append(r, x.e)
	}
	return r
}

// ---------------- Wissen ----------------

func wissenSpeichern(titel, quelle, art, text string) *WissensDok {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	gedMu.Lock()
	defer gedMu.Unlock()
	// gleiches Dokument (gleiche Quelle/Titel) ersetzen statt doppelt speichern
	for i, alt := range wissen {
		if (quelle != "" && alt.Quelle == quelle && alt.Art == art) || (alt.Titel == titel && alt.Art == art) {
			wissen = append(wissen[:i], wissen[i+1:]...)
			_ = os.Remove(filepath.Join(gedDir(), "wissen", alt.ID+".json"))
			break
		}
	}
	w := &WissensDok{ID: zufallsHex(6), Titel: kurz(titel, 150), Quelle: quelle, Art: art, Zeit: time.Now().UnixMilli(), Text: kurz(text, 400000)}
	d, _ := json.Marshal(w)
	_ = os.WriteFile(filepath.Join(gedDir(), "wissen", w.ID+".json"), d, 0o644)
	wissen = append([]*WissensDok{w}, wissen...)
	neuIndexieren()
	return w
}

func wissenLoeschen(id string) bool {
	gedMu.Lock()
	defer gedMu.Unlock()
	for i, w := range wissen {
		if w.ID == id {
			wissen = append(wissen[:i], wissen[i+1:]...)
			_ = os.Remove(filepath.Join(gedDir(), "wissen", id+".json"))
			neuIndexieren()
			return true
		}
	}
	return false
}

type WissenInfo struct {
	ID      string `json:"id"`
	Titel   string `json:"titel"`
	Quelle  string `json:"quelle"`
	Art     string `json:"art"`
	Zeit    int64  `json:"zeit"`
	Zeichen int    `json:"zeichen"`
	Vorscha string `json:"vorschau"`
}

func wissenListe() []WissenInfo {
	gedMu.Lock()
	defer gedMu.Unlock()
	r := []WissenInfo{}
	for _, w := range wissen {
		r = append(r, WissenInfo{w.ID, w.Titel, w.Quelle, w.Art, w.Zeit, len([]rune(w.Text)), kurz(strings.ReplaceAll(w.Text, "\n", " "), 160)})
	}
	return r
}

type Fundstelle struct {
	Titel, Quelle, Art, Text string
	Punkte                   float64
}

// wissenSuchen findet die passendsten Abschnitte (BM25).
func wissenSuchen(frage string, max, maxZeichen int) []Fundstelle {
	gedMu.Lock()
	defer gedMu.Unlock()
	if len(stuecke) == 0 {
		return nil
	}
	tf, _ := zaehle(frage)
	if len(tf) == 0 {
		return nil
	}
	gesamt := 0
	for _, s := range stuecke {
		gesamt += s.laeng
	}
	avg := float64(gesamt) / float64(len(stuecke))
	N := float64(len(stuecke))
	type wert struct {
		i int
		p float64
	}
	var w []wert
	for i, s := range stuecke {
		p := 0.0
		for k := range tf {
			f := float64(s.tf[k])
			if f == 0 {
				continue
			}
			df := float64(dfIndex[k])
			idf := math.Log(1 + (N-df+0.5)/(df+0.5))
			p += idf * f * 2.2 / (f + 1.2*(0.25+0.75*float64(s.laeng)/avg))
		}
		if p > 0 {
			w = append(w, wert{i, p})
		}
	}
	sort.Slice(w, func(a, b int) bool { return w[a].p > w[b].p })
	var r []Fundstelle
	zeichen := 0
	for _, x := range w {
		if len(r) >= max || x.p < 1.0 {
			break
		}
		s := stuecke[x.i]
		if zeichen+len(s.text) > maxZeichen && len(r) > 0 {
			break
		}
		zeichen += len(s.text)
		r = append(r, Fundstelle{s.dok.Titel, s.dok.Quelle, s.dok.Art, s.text, x.p})
	}
	return r
}

// ---------------- Automatisch dazulernen ----------------

// lerneAusNachricht schaut, ob der Nutzer etwas Dauerhaftes über sich gesagt hat, und merkt es sich.
func lerneAusNachricht(nachricht, antwort string) {
	if cfg.DazulernenAus || len([]rune(nachricht)) < 12 {
		return
	}
	var bekannt strings.Builder
	for _, e := range relevanteErinnerungen(nachricht, 25) {
		bekannt.WriteString("- " + e.Text + "\n")
	}
	prompt := "Nachricht des Nutzers:\n\"\"\"" + kurz(nachricht, 3000) + "\"\"\"\n\n" +
		"Was du schon weisst:\n" + bekannt.String() + "\n" +
		"Enthält die Nachricht etwas Dauerhaftes, das du dir für künftige Gespräche merken solltest? " +
		"Zum Beispiel: Name, Infos über den Nutzer, seine Projekte, Vorlieben, wie er Antworten haben will, Korrekturen an dir. " +
		"NUR was der Nutzer selbst klar sagt. Nichts Erfundenes, keine einmaligen Fragen, keine Passwörter, Keys oder Zahlen von Konten. Nichts, was du schon weisst. " +
		"Schreib jeden Punkt als kurzen Satz in der 3. Person (z.B. \"Der Nutzer heisst ...\"). " +
		"Antworte NUR mit JSON: {\"merken\":[{\"text\":\"...\",\"art\":\"ich|vorliebe|projekt|korrektur\"}]} – wenn nichts: {\"merken\":[]}"
	var r struct {
		Merken []struct{ Text, Art string }
	}
	if frageJSON([]Msg{{"user", prompt}}, "Du bist das Gedächtnis eines Assistenten. Du bist sparsam und merkst dir nur Wichtiges.",
		schemaObjekt(map[string]any{"merken": map[string]any{"type": "array", "items": schemaObjekt(map[string]any{"text": sText, "art": sText}, "text", "art")}}, "merken"), 400, &r) != nil {
		return
	}
	for i, m := range r.Merken {
		if i >= 3 || strings.TrimSpace(m.Text) == "" {
			break
		}
		if !strings.Contains("ich vorliebe projekt korrektur", m.Art) || m.Art == "" {
			m.Art = "sonstiges"
		}
		erinnerungMerken(m.Text, m.Art)
	}
}

var merkBefehle = []string{"merk dir", "merke dir", "merk:", "merk das", "merke das", "speicher dir", "speichere dir", "vergiss nicht", "remember"}
var vergissBefehle = []string{"vergiss", "lösch die erinnerung", "losch die erinnerung", "forget"}

func istBefehl(nachricht string, liste []string) (bool, string) {
	l := strings.ToLower(strings.TrimSpace(nachricht))
	for _, b := range liste {
		if strings.HasPrefix(l, b) {
			rest := strings.TrimSpace(string([]rune(strings.TrimSpace(nachricht))[len([]rune(b)):]))
			rest = strings.TrimLeft(rest, ":,- ")
			return true, rest
		}
	}
	return false, ""
}

// vergissPassendes löscht Erinnerungen, die zur Anfrage passen.
func vergissPassendes(was string) []string {
	alle := alleErinnerungen()
	if len(alle) == 0 || strings.TrimSpace(was) == "" {
		return nil
	}
	var liste strings.Builder
	for _, e := range alle {
		fmt.Fprintf(&liste, "%s: %s\n", e.ID, e.Text)
	}
	var r struct{ Loeschen []string }
	var weg []string
	if frageJSON([]Msg{{"user", "Erinnerungen:\n" + liste.String() + "\nDer Nutzer sagt: vergiss " + was +
		"\n\nWelche Erinnerungen (IDs) soll ich löschen?"}}, "Du verwaltest ein Gedächtnis.", schemaObjekt(map[string]any{"loeschen": sListe}, "loeschen"), 200, &r) == nil {
		for _, id := range r.Loeschen {
			for _, e := range alle {
				if e.ID == id && erinnerungLoeschen(id) {
					weg = append(weg, e.Text)
				}
			}
		}
	}
	return weg
}

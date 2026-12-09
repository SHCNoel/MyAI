package main

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed ui/index.html
var uiDateien embed.FS

type Logger func(string)

// ---------------- Jobs mit Live-Fortschritt ----------------

type Job struct {
	mu       sync.Mutex
	logs     []string
	teilText string
	teilNr   int
	ergebnis any
	fehler   string
	fertig   bool
}

func (j *Job) log(s string) {
	j.mu.Lock()
	j.logs = append(j.logs, s)
	j.mu.Unlock()
}

func (j *Job) teil(s string) {
	j.mu.Lock()
	j.teilText = s
	j.teilNr++
	j.mu.Unlock()
}

func (j *Job) ende(erg any, fehler string) {
	j.mu.Lock()
	j.ergebnis, j.fehler, j.fertig = erg, fehler, true
	j.mu.Unlock()
}

var (
	jobsMu      sync.Mutex
	jobs        = map[string]*Job{}
	aktiveJobs  int
	letzterPing = time.Now()
	pingMu      sync.Mutex
	tschuessUm  time.Time
)

type JobAnfrage struct {
	Art      string `json:"art"`
	Verlauf  []Msg  `json:"verlauf"`
	Optionen struct {
		Sekunden   int    `json:"sekunden"`
		Hoch       bool   `json:"hoch"`
		Stil       string `json:"stil"`
		Sprache    string `json:"sprache"`
		Anzahl     int    `json:"anzahl"`
		Verbessern bool   `json:"verbessern"`
		Recherche  string `json:"recherche"`
		Komponente string `json:"komponente"`
		Ziel       string `json:"ziel"`
	} `json:"optionen"`
	Anhaenge []Anhang `json:"anhaenge"`
}

func dateiURL(abs string) string {
	rel, err := filepath.Rel(ausgabeDir(), abs)
	if err != nil {
		return ""
	}
	teile := strings.Split(filepath.ToSlash(rel), "/")
	for i, t := range teile {
		teile[i] = url.PathEscape(t)
	}
	return "/datei/" + strings.Join(teile, "/")
}

func fehlerLoggen(s string) {
	f, err := os.OpenFile(filepath.Join(appDir, "fehler.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(f, "%s  %s\n", time.Now().Format(time.RFC3339), s)
		f.Close()
	}
}

func starteJob(a JobAnfrage) string {
	id := zufallsHex(8)
	j := &Job{}
	jobsMu.Lock()
	jobs[id] = j
	aktiveJobs++
	jobsMu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				j.ende(nil, fmt.Sprint("Absturz: ", r))
				fehlerLoggen(fmt.Sprint("Absturz: ", r))
			}
			jobsMu.Lock()
			aktiveJobs--
			jobsMu.Unlock()
			time.AfterFunc(10*time.Minute, func() { jobsMu.Lock(); delete(jobs, id); jobsMu.Unlock() })
		}()
		erg, err := fuehreAus(a, j.log, j.teil)
		if err != nil {
			fehlerLoggen(a.Art + ": " + err.Error())
			j.ende(nil, err.Error())
			return
		}
		j.ende(erg, "")
	}()
	return id
}

func letzteNutzerNachricht(v []Msg) string {
	for i := len(v) - 1; i >= 0; i-- {
		if v[i].Role == "user" {
			return strings.TrimSpace(v[i].Content)
		}
	}
	return ""
}

func fuehreAus(a JobAnfrage, log Logger, teil func(string)) (any, error) {
	auftrag := letzteNutzerNachricht(a.Verlauf)
	if auftrag == "" && a.Art != "status" && a.Art != "setup" && a.Art != "umzug" {
		return nil, errors.New("leere Nachricht")
	}
	o := a.Optionen
	switch a.Art {
	case "chat", "text", "code":
		erg, err := denke(a.Art, a.Verlauf, o.Recherche, a.Anhaenge, log, teil)
		if err != nil {
			return nil, err
		}
		txt, _ := erg["text"].(string)
		if a.Art == "code" {
			name := auftrag
			for _, m := range a.Verlauf {
				if m.Role == "user" {
					name = m.Content
					break
				}
			}
			ordner := neuerOrdner("code_" + name)
			if p := codeSpeichern(txt, name, ordner); p != "" {
				erg["datei"], erg["dateiname"], erg["ordner"] = p, filepath.Base(p), ordner
			} else {
				_ = os.Remove(ordner)
			}
		}
		if a.Art == "text" {
			ordner := neuerOrdner("text_" + auftrag)
			p := filepath.Join(ordner, "text.txt")
			if os.WriteFile(p, []byte(txt), 0o644) == nil {
				erg["datei"], erg["dateiname"], erg["ordner"] = p, filepath.Base(p), ordner
			}
		}
		return erg, nil

	case "video":
		if o.Sekunden < 15 || o.Sekunden > 300 {
			o.Sekunden = 60
		}
		if o.Stil == "" {
			o.Stil = "spannend"
		}
		if o.Sprache == "" {
			o.Sprache = "Deutsch"
		}
		start := time.Now()
		v, err := macheVideo(auftrag, o.Sekunden, o.Stil, o.Hoch, o.Sprache, o.Recherche, log)
		if err != nil {
			return nil, err
		}
		szenen := []map[string]string{}
		for _, s := range v.Script.Szenen {
			szenen = append(szenen, map[string]string{"text": s.Text})
		}
		return map[string]any{
			"video": dateiURL(v.Pfad), "poster": dateiURL(v.Poster), "pfad": v.Pfad, "ordner": v.Ordner, "titel": v.Titel,
			"szenen": szenen, "hoch": o.Hoch, "dauer": time.Since(start).Round(time.Second).String(),
			"gehirn": anbieterNamen[letzterAnbieter],
		}, nil

	case "bild":
		if o.Anzahl < 1 || o.Anzahl > 8 {
			o.Anzahl = 2
		}
		ordner, pfade, prompt, err := macheBilder(auftrag, o.Anzahl, o.Hoch, o.Verbessern, log)
		if err != nil {
			return nil, err
		}
		var urls []string
		for _, p := range pfade {
			urls = append(urls, dateiURL(p))
		}
		return map[string]any{"bilder": urls, "ordner": ordner, "prompt": prompt, "hoch": o.Hoch}, nil

	case "status":
		return map[string]any{"zeilen": statusPruefen(log)}, nil

	case "umzug":
		return speicherortAendern(o.Komponente, o.Ziel, true, log)

	case "setup":
		was := o.Komponente
		if was == "" {
			was = "alle"
		}
		return einrichten(was, log)
	}
	return nil, errors.New("unbekannte Aufgabe: " + a.Art)
}

type StatusZeile struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Text string `json:"text"`
	Opt  bool   `json:"optional"`
}

func statusPruefen(log Logger) []StatusZeile {
	var z []StatusZeile
	hw := hardware()
	gpu := "keine erkannt"
	if len(hw.GPUs) > 0 {
		gpu = strings.Join(hw.GPUs, ", ")
	}
	z = append(z, StatusZeile{"Dein PC", true, fmt.Sprintf("%.0f GB Arbeitsspeicher · Grafik: %s", hw.RAM, gpu), true})
	for _, k := range komponenten() {
		text := "bereit"
		if !k.Bereit {
			text = "noch nicht eingerichtet – Einrichtung starten (" + k.Groesse + ")"
		}
		z = append(z, StatusZeile{k.Name, k.Bereit, text, !k.Noetig})
	}
	if gehirnBereit() {
		log("Prüfe Gehirn ...")
		if a, err := frageText("Sag in einem kurzen Satz Hallo.", "", 60); err != nil {
			z = append(z, StatusZeile{"Gehirn-Test", false, err.Error(), false})
		} else {
			z = append(z, StatusZeile{"Gehirn-Test", true, cfg.OllamaModell + " – „" + kurz(a, 80) + "“", false})
		}
	}
	if stimmeBereit() && ffmpegBereit(nil) == nil {
		log("Prüfe Stimme ...")
		tmp, _ := os.MkdirTemp("", "kistatus")
		if _, n, _, err := sprichMit("Hallo, das ist ein Test.", filepath.Join(tmp, "t"), nil); err != nil {
			z = append(z, StatusZeile{"Stimmen-Test", false, kurz(err.Error(), 300), false})
		} else {
			z = append(z, StatusZeile{"Stimmen-Test", true, n, false})
		}
		os.RemoveAll(tmp)
	}
	log("Prüfe Internet-Recherche ...")
	if t, err := sucheDDG("Bern Schweiz"); err == nil && len(t) > 0 {
		z = append(z, StatusZeile{"Recherche (Internet)", true, "funktioniert", false})
	} else if w, err2 := sucheWikipedia("Bern", "de"); err2 == nil && len(w) > 0 {
		z = append(z, StatusZeile{"Recherche (Internet)", true, "nur Wikipedia (DuckDuckGo blockiert gerade)", false})
	} else {
		z = append(z, StatusZeile{"Recherche (Internet)", false, "keine Suche möglich – Internet?", true})
	}
	z = append(z, StatusZeile{"Gedächtnis", true, fmt.Sprintf("%d Erinnerungen über dich, %d Dinge im Wissen", len(alleErinnerungen()), len(wissenListe())), true})
	m := musikFinden()
	z = append(z, StatusZeile{"Hintergrundmusik", true, map[bool]string{true: "eigene Musik: " + filepath.Base(m), false: "wird automatisch komponiert (eigene .mp3 in den Musik-Ordner legen)"}[m != ""], true})
	return z
}

// ---------------- HTTP ----------------

func jsonAntwort(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func jsonLesen(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 50<<20)).Decode(v)
}

func innerhalb(basis, pfad string) bool {
	rel, err := filepath.Rel(basis, pfad)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var idMuster = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func verlaufDir() string {
	d := filepath.Join(appDir, "verlauf")
	_ = os.MkdirAll(d, 0o755)
	return d
}

var stimmenListe = []string{
	"de-CH-JanNeural", "de-CH-LeniNeural", "de-DE-ConradNeural", "de-DE-KatjaNeural", "de-DE-KillianNeural",
	"de-DE-AmalaNeural", "de-DE-FlorianMultilingualNeural", "de-DE-SeraphinaMultilingualNeural", "de-AT-JonasNeural", "de-AT-IngridNeural",
	"en-US-AndrewNeural", "en-US-AvaNeural", "en-US-GuyNeural", "en-US-JennyNeural", "en-GB-RyanNeural",
	"fr-FR-HenriNeural", "it-IT-DiegoNeural", "es-ES-AlvaroNeural",
}

func router() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		d, _ := uiDateien.ReadFile("ui/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(d)
	})

	mux.HandleFunc("/icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(iconPNG(256))
	})

	mux.HandleFunc("/datei/", func(w http.ResponseWriter, r *http.Request) {
		rel := filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/datei/"))
		abs := filepath.Join(ausgabeDir(), rel)
		if !existiert(abs) && strings.HasPrefix(filepath.ToSlash(rel), "ausgabe/") { // Links aus älteren Versionen
			abs = filepath.Join(ausgabeDir(), strings.TrimPrefix(filepath.ToSlash(rel), "ausgabe/"))
		}
		if !innerhalb(ausgabeDir(), abs) {
			http.Error(w, "verboten", http.StatusForbidden)
			return
		}
		http.ServeFile(w, r, abs)
	})

	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		pingMu.Lock()
		letzterPing, tschuessUm = time.Now(), time.Time{}
		pingMu.Unlock()
		jsonAntwort(w, map[string]any{"ok": true, "version": VERSION})
	})

	mux.HandleFunc("/api/beenden", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
		go func() {
			time.Sleep(300 * time.Millisecond)
			ollamaStoppen()
			_ = os.Remove(filepath.Join(appDir, ".laeuft"))
			os.Exit(0)
		}()
	})
	mux.HandleFunc("/api/tschuess", func(w http.ResponseWriter, r *http.Request) {
		pingMu.Lock()
		tschuessUm = time.Now()
		pingMu.Unlock()
		w.WriteHeader(204)
	})

	mux.HandleFunc("/api/job", func(w http.ResponseWriter, r *http.Request) {
		var a JobAnfrage
		if err := jsonLesen(r, &a); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonAntwort(w, map[string]string{"id": starteJob(a)})
	})

	mux.HandleFunc("/api/job/events", func(w http.ResponseWriter, r *http.Request) {
		jobsMu.Lock()
		j := jobs[r.URL.Query().Get("id")]
		jobsMu.Unlock()
		if j == nil {
			http.Error(w, "unbekannter Job", 404)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		fl, _ := w.(http.Flusher)
		idx, _ := strconv.Atoi(r.Header.Get("Last-Event-ID"))
		senden := func(ereignis string, daten any, nr int) {
			b, _ := json.Marshal(daten)
			if nr > 0 {
				fmt.Fprintf(w, "id: %d\n", nr)
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ereignis, b)
		}
		fmt.Fprint(w, "retry: 1500\n\n")
		gesendetTeil := 0
		for {
			j.mu.Lock()
			if idx > len(j.logs) {
				idx = len(j.logs)
			}
			neue := append([]string(nil), j.logs[idx:]...)
			fertig, erg, fehler := j.fertig, j.ergebnis, j.fehler
			teilText, teilNr := j.teilText, j.teilNr
			j.mu.Unlock()
			for _, l := range neue {
				idx++
				senden("log", l, idx)
			}
			if teilNr != gesendetTeil && !fertig {
				gesendetTeil = teilNr
				senden("teil", teilText, 0)
			}
			if fertig {
				if fehler != "" {
					senden("fehler", fehler, 0)
				} else {
					senden("fertig", erg, 0)
				}
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	})

	mux.HandleFunc("/api/einstellungen", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var neu struct {
				Config       Config `json:"config"`
				ClaudeKey    string `json:"claude_key"`
				KeyLoeschen  bool   `json:"key_loeschen"`
				FishKey      string `json:"fish_key"`
				FishLoeschen bool   `json:"fish_loeschen"`
				PollKey      string `json:"poll_key"`
				PollLoeschen bool   `json:"poll_loeschen"`
			}
			if err := jsonLesen(r, &neu); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			neu.Config.Hinweis = standardConfig().Hinweis
			if neu.Config.FPS <= 0 {
				neu.Config.FPS = 30
			}
			cfg = neu.Config
			d, _ := json.MarshalIndent(cfg, "", "  ")
			_ = os.WriteFile(filepath.Join(appDir, "config.json"), d, 0o644)
			keyPfad := filepath.Join(appDir, "claude_key.txt")
			if neu.KeyLoeschen {
				_ = os.Remove(keyPfad)
				claudeKey = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
			} else if k := strings.TrimSpace(neu.ClaudeKey); k != "" {
				_ = os.WriteFile(keyPfad, []byte(k), 0o600)
				claudeKey = k
			}
			pollPfad := filepath.Join(appDir, "pollinations_key.txt")
			if neu.PollLoeschen {
				_ = os.Remove(pollPfad)
				pollKey = ""
			} else if k := strings.TrimSpace(neu.PollKey); k != "" {
				_ = os.WriteFile(pollPfad, []byte(k), 0o600)
				pollKey = k
			}
			fishPfad := filepath.Join(appDir, "fish_key.txt")
			if neu.FishLoeschen {
				_ = os.Remove(fishPfad)
				fishKey = ""
			} else if k := strings.TrimSpace(neu.FishKey); k != "" {
				_ = os.WriteFile(fishPfad, []byte(k), 0o600)
				fishKey = k
			}
		}
		jsonAntwort(w, map[string]any{"config": cfg, "key_gesetzt": claudeKey != "", "fish_gesetzt": fishKey != "", "poll_gesetzt": pollKey != "", "ollama": ollamaLaeuft(), "ollama_modell": cfg.OllamaModell, "stimmen": stimmenListe, "version": VERSION, "ordner": appDir})
	})

	// ---------- Gedächtnis & Wissen ----------
	mux.HandleFunc("/api/gedaechtnis", func(w http.ResponseWriter, r *http.Request) {
		jsonAntwort(w, map[string]any{"erinnerungen": alleErinnerungen(), "wissen": wissenListe()})
	})
	mux.HandleFunc("/api/gedaechtnis/neu", func(w http.ResponseWriter, r *http.Request) {
		seit, _ := strconv.ParseInt(r.URL.Query().Get("seit"), 10, 64)
		e := erinnerungenSeit(seit)
		if e == nil {
			e = []Erinnerung{}
		}
		jsonAntwort(w, e)
	})
	mux.HandleFunc("/api/gedaechtnis/erinnerung", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ ID, Text, Art string }
		if err := jsonLesen(r, &a); err != nil || strings.TrimSpace(a.Text) == "" {
			http.Error(w, "leer", 400)
			return
		}
		if a.ID != "" {
			erinnerungLoeschen(a.ID)
		}
		if a.Art == "" {
			a.Art = "sonstiges"
		}
		jsonAntwort(w, erinnerungMerken(a.Text, a.Art))
	})
	mux.HandleFunc("/api/gedaechtnis/erinnerung/loeschen", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ ID string }
		_ = jsonLesen(r, &a)
		erinnerungLoeschen(a.ID)
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/gedaechtnis/wissen", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Titel, Text, URL, Quelle, Art string }
		if err := jsonLesen(r, &a); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if a.URL != "" {
			titel, txt, err := seiteLesen(strings.TrimSpace(a.URL))
			if err != nil || strings.TrimSpace(txt) == "" {
				http.Error(w, "Seite konnte nicht gelesen werden: "+kurzerFehler(errors.New(fmt.Sprint(err))), 400)
				return
			}
			if a.Titel == "" {
				a.Titel = titel
			}
			jsonAntwort(w, wissenSpeichern(a.Titel, a.URL, "link", txt))
			return
		}
		if strings.TrimSpace(a.Text) == "" {
			http.Error(w, "leer", 400)
			return
		}
		if a.Titel == "" {
			a.Titel = kurz(strings.SplitN(strings.TrimSpace(a.Text), "\n", 2)[0], 60)
		}
		if a.Art == "" {
			a.Art = "text"
		}
		jsonAntwort(w, wissenSpeichern(a.Titel, a.Quelle, a.Art, a.Text))
	})
	mux.HandleFunc("/api/gedaechtnis/wissen/get", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		gedMu.Lock()
		defer gedMu.Unlock()
		for _, d := range wissen {
			if d.ID == id {
				jsonAntwort(w, d)
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/gedaechtnis/wissen/loeschen", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ ID string }
		_ = jsonLesen(r, &a)
		wissenLoeschen(a.ID)
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/anhang", func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			Name  string `json:"name"`
			Daten string `json:"daten"`
		}
		if err := jsonLesen(r, &a); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		roh, err := base64.StdEncoding.DecodeString(a.Daten)
		if err != nil {
			http.Error(w, "Datei kaputt", 400)
			return
		}
		txt, err := textAusDatei(a.Name, roh)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonAntwort(w, map[string]any{"name": a.Name, "text": txt, "zeichen": len([]rune(txt))})
	})
	mux.HandleFunc("/api/feedback", func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			Gut                   bool
			Frage, Antwort, Grund string
		}
		if err := jsonLesen(r, &a); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if a.Gut {
			wissenSpeichern("Gutes Beispiel: "+kurz(a.Frage, 80), "", "beispiel", "Frage des Nutzers: "+a.Frage+"\n\nAntwort, die ihm gefallen hat:\n"+kurz(a.Antwort, 8000))
		} else {
			t := "Bei der Frage „" + kurz(a.Frage, 150) + "“ war eine Antwort schlecht"
			if strings.TrimSpace(a.Grund) != "" {
				t += ": " + a.Grund
			}
			erinnerungMerken(t, "korrektur")
		}
		w.WriteHeader(204)
	})

	// Bilder aus dem Internet über die App laden (kein Webseiten-Besuch nötig)
	mux.HandleFunc("/api/bild", func(w http.ResponseWriter, r *http.Request) {
		u := r.URL.Query().Get("u")
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			http.Error(w, "ungültig", 400)
			return
		}
		a, err := httpAnfrage("GET", u, map[string]string{"User-Agent": browserUA, "Accept": "image/*"}, nil, 30*time.Second)
		if err != nil || a.Status != 200 || !strings.HasPrefix(a.Typ, "image/") || len(a.Daten) > 20<<20 {
			http.Error(w, "kein Bild", 404)
			return
		}
		w.Header().Set("Content-Type", a.Typ)
		w.Header().Set("Cache-Control", "max-age=86400")
		_, _ = w.Write(a.Daten)
	})
	// Leser: Webseite als sauberen Text in der App anzeigen
	mux.HandleFunc("/api/lesen", func(w http.ResponseWriter, r *http.Request) {
		u := r.URL.Query().Get("u")
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			http.Error(w, "ungültig", 400)
			return
		}
		titel, txt, err := seiteLesen(u)
		if err != nil {
			http.Error(w, "Seite konnte nicht gelesen werden: "+kurzerFehler(err), 400)
			return
		}
		jsonAntwort(w, map[string]any{"titel": titel, "text": kurz(txt, 60000), "url": u, "domain": domain(u)})
	})
	mux.HandleFunc("/api/browser", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ URL string }
		_ = jsonLesen(r, &a)
		if strings.HasPrefix(a.URL, "http") {
			imBrowserOeffnen(a.URL)
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if err := updateInstallieren(nil); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			jsonAntwort(w, map[string]bool{"ok": true})
			return
		}
		updateMu.Lock()
		i := letztesInfo
		updateMu.Unlock()
		if i == nil || r.URL.Query().Get("neu") != "" {
			x := updatePruefen()
			i = &x
		}
		jsonAntwort(w, i)
	})
	mux.HandleFunc("/api/github-token", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Token string }
		_ = jsonLesen(r, &a)
		p := filepath.Join(appDir, "github_token.txt")
		if strings.TrimSpace(a.Token) == "" {
			_ = os.Remove(p)
		} else {
			_ = os.WriteFile(p, []byte(strings.TrimSpace(a.Token)), 0o600)
		}
		jsonAntwort(w, updatePruefen())
	})
	mux.HandleFunc("/api/stimme/test", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ ID string }
		_ = jsonLesen(r, &a)
		alt := cfg.Stimme
		if a.ID != "" {
			cfg.Stimme = a.ID
		}
		defer func() { cfg.Stimme = alt }()
		if !stimmeBereit() {
			if err := stimmeEinrichten(func(string) {}); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		if err := ffmpegBereit(nil); err != nil {
			http.Error(w, "Videoschnitt (ffmpeg) fehlt noch – zuerst Einrichtung starten", 400)
			return
		}
		basis := filepath.Join(ausgabeDir(), "_stimmtest")
		p, _, _, err := sprichMit("Hallo! So klinge ich in deinen Videos. Wie gefällt dir meine Stimme?", basis, nil)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonAntwort(w, map[string]string{"url": dateiURL(p) + "?t=" + fmt.Sprint(time.Now().UnixMilli())})
	})
	mux.HandleFunc("/api/speicherorte", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var a struct {
				Art, Pfad string
			}
			_ = jsonLesen(r, &a)
			if _, err := speicherortAendern(a.Art, a.Pfad, false, nil); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		jsonAntwort(w, speicherorte())
	})
	mux.HandleFunc("/api/ordner/liste", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("p")
		if p == "" {
			jsonAntwort(w, map[string]any{"laufwerke": laufwerke(), "home": filepath.Dir(installOrdnerOderApp())})
			return
		}
		o, err := unterordner(p)
		if err != nil {
			http.Error(w, "Ordner nicht lesbar", 400)
			return
		}
		eltern := filepath.Dir(p)
		if eltern == p {
			eltern = ""
		}
		type eintrag struct {
			Name string `json:"name"`
			Pfad string `json:"pfad"`
		}
		liste := []eintrag{}
		for _, n := range o {
			liste = append(liste, eintrag{n, filepath.Join(p, n)})
		}
		jsonAntwort(w, map[string]any{"pfad": p, "ordner": liste, "eltern": eltern, "frei_gb": freierPlatzGB(p)})
	})
	mux.HandleFunc("/api/ordner/ziel", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Art, Pfad string }
		_ = jsonLesen(r, &a)
		p := filepath.Clean(a.Pfad)
		if a.Art == "ki" && !strings.EqualFold(filepath.Base(p), "MyAI-KI") && !strings.EqualFold(p, filepath.Clean(toolsDir())) {
			if e, _ := os.ReadDir(p); len(e) > 0 { // nie direkt in einen vollen Ordner – eigener Unterordner
				p = filepath.Join(p, "MyAI-KI")
			}
		}
		jsonAntwort(w, map[string]any{"pfad": p, "frei_gb": freierPlatzGB(p)})
	})
	mux.HandleFunc("/api/ordner/neu", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Pfad, Name string }
		_ = jsonLesen(r, &a)
		n := strings.TrimSpace(a.Name)
		if n == "" || strings.ContainsAny(n, `\/:*?"<>|`) {
			http.Error(w, "ungültiger Name", 400)
			return
		}
		p := filepath.Join(a.Pfad, n)
		if err := os.MkdirAll(p, 0o755); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonAntwort(w, map[string]string{"pfad": p})
	})
	mux.HandleFunc("/api/ordner/waehlen", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Art string }
		_ = jsonLesen(r, &a)
		titel := map[string]string{"ki": "Wo soll die KI gespeichert werden? (braucht 5–9 GB)", "ausgabe": "Wo sollen deine fertigen Videos, Bilder und Dateien landen?"}[a.Art]
		start := map[string]string{"ki": toolsDir(), "ausgabe": ausgabeDir()}[a.Art]
		p, err := ordnerWaehlen(titel, start)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if p == "" {
			jsonAntwort(w, map[string]any{"abgebrochen": true})
			return
		}
		if a.Art == "ki" && !strings.EqualFold(filepath.Base(p), "MyAI-KI") && !strings.EqualFold(filepath.Clean(p), filepath.Clean(toolsDir())) {
			if eintraege, _ := os.ReadDir(p); len(eintraege) > 0 { // nie direkt in einen vollen Ordner – eigener Unterordner
				p = filepath.Join(p, "MyAI-KI")
			}
		}
		jsonAntwort(w, map[string]any{"pfad": p, "frei_gb": freierPlatzGB(filepath.Dir(p))})
	})
	mux.HandleFunc("/api/einrichtung", func(w http.ResponseWriter, r *http.Request) {
		jsonAntwort(w, map[string]any{"komponenten": komponenten(), "hardware": hardware(), "stimmen": piperStimmen})
	})

	mux.HandleFunc("/api/oeffnen", func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			Pfad string `json:"pfad"`
		}
		_ = jsonLesen(r, &a)
		p := a.Pfad
		switch p {
		case "ausgabe":
			p = ausgabeDir()
		case "musik":
			p = musikDir()
		case "ki", "tools":
			p = toolsDir()
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(appDir, p)
		}
		if !innerhalb(appDir, p) && !innerhalb(ausgabeDir(), p) && !innerhalb(toolsDir(), p) {
			http.Error(w, "verboten", 403)
			return
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			p = filepath.Dir(p)
		}
		_ = os.MkdirAll(p, 0o755)
		ordnerOeffnen(p)
		w.WriteHeader(204)
	})

	mux.HandleFunc("/api/verknuepfung", func(w http.ResponseWriter, r *http.Request) {
		if err := verknuepfungenErstellen(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	})

	mux.HandleFunc("/api/verlauf", func(w http.ResponseWriter, r *http.Request) {
		type eintrag struct {
			ID    string `json:"id"`
			Titel string `json:"titel"`
			Zeit  int64  `json:"zeit"`
		}
		liste := []eintrag{}
		dateien, _ := os.ReadDir(verlaufDir())
		for _, d := range dateien {
			if !strings.HasSuffix(d.Name(), ".json") {
				continue
			}
			daten, err := os.ReadFile(filepath.Join(verlaufDir(), d.Name()))
			if err != nil {
				continue
			}
			var k struct {
				Titel string `json:"titel"`
			}
			_ = json.Unmarshal(daten, &k)
			info, _ := d.Info()
			zeit := int64(0)
			if info != nil {
				zeit = info.ModTime().UnixMilli()
			}
			liste = append(liste, eintrag{strings.TrimSuffix(d.Name(), ".json"), k.Titel, zeit})
		}
		sort.Slice(liste, func(i, j int) bool { return liste[i].Zeit > liste[j].Zeit })
		jsonAntwort(w, liste)
	})

	mux.HandleFunc("/api/verlauf/get", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if !idMuster.MatchString(id) {
			http.Error(w, "ungültig", 400)
			return
		}
		d, err := os.ReadFile(filepath.Join(verlaufDir(), id+".json"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(d)
	})

	mux.HandleFunc("/api/verlauf/speichern", func(w http.ResponseWriter, r *http.Request) {
		var k map[string]any
		if err := jsonLesen(r, &k); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		id, _ := k["id"].(string)
		if !idMuster.MatchString(id) {
			http.Error(w, "ungültig", 400)
			return
		}
		d, _ := json.Marshal(k)
		_ = os.WriteFile(filepath.Join(verlaufDir(), id+".json"), d, 0o644)
		w.WriteHeader(204)
	})

	mux.HandleFunc("/api/verlauf/loeschen", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if idMuster.MatchString(id) {
			_ = os.Remove(filepath.Join(verlaufDir(), id+".json"))
		}
		w.WriteHeader(204)
	})

	// Nur Anfragen von der eigenen App zulassen (Schutz vor fremden Webseiten)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "verboten", 403)
			return
		}
		if h := strings.Split(r.Host, ":")[0]; h != "127.0.0.1" && h != "localhost" {
			http.Error(w, "verboten", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

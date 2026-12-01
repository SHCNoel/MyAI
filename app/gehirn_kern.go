package main

// Das Kernstück: baut für jede Frage den Kontext aus Gedächtnis, Wissen, Anhängen, Links und Recherche
// und lernt danach aus dem Gespräch.

import (
	"fmt"
	"strings"
	"time"
)

type Anhang struct {
	Name      string `json:"name"`
	Text      string `json:"text"`
	Speichern bool   `json:"speichern"`
}

func frageRoh(msgs []Msg, system string, maxTok int) (string, error) {
	return frage(msgs, system, maxTok)
}

var wochentage = []string{"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"}
var monate = []string{"", "Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"}

func heuteText() string {
	t := time.Now()
	return fmt.Sprintf("%s, %d. %s %d, %02d:%02d Uhr", wochentage[t.Weekday()], t.Day(), monate[t.Month()], t.Year(), t.Hour(), t.Minute())
}

// baueSystem ergänzt den Grund-Prompt mit Datum, Gedächtnis, Wissen und Zusatz-Infos.
func baueSystem(basis, frage string, zusatz ...string) string {
	var sb strings.Builder
	sb.WriteString(basis)
	sb.WriteString("\n\nHeute ist " + heuteText() + ".")

	if mem := relevanteErinnerungen(frage, 30); len(mem) > 0 {
		sb.WriteString("\n\n## Dein Gedächtnis über den Nutzer\n")
		for _, e := range mem {
			sb.WriteString("- " + e.Text + "\n")
		}
		sb.WriteString("Nutze das ganz natürlich, wenn es passt, ohne es aufzuzählen. Korrekturen und Vorlieben immer beachten.")
	}
	if funde := wissenSuchen(frage, 4, 5500); len(funde) > 0 {
		sb.WriteString("\n\n## Aus deinem Wissensspeicher (vom Nutzer gezeigt oder früher von dir gelernt)\n")
		for _, f := range funde {
			fmt.Fprintf(&sb, "\n### %s (%s)\n%s\n", f.Titel, artName(f.Art), f.Text)
		}
		sb.WriteString("\nWenn dieses Wissen zur Frage passt, verwende es bevorzugt.")
	}
	for _, z := range zusatz {
		if strings.TrimSpace(z) != "" {
			sb.WriteString("\n\n" + z)
		}
	}
	return sb.String()
}

func artName(a string) string {
	switch a {
	case "datei":
		return "Datei vom Nutzer"
	case "link":
		return "Webseite vom Nutzer"
	case "recherche":
		return "frühere Recherche"
	case "beispiel":
		return "Antwort, die dem Nutzer gefallen hat"
	case "text":
		return "vom Nutzer eingetragen"
	}
	return a
}

var lernWoerter = []string{"lern", "merk", "speicher", "lies", "schau dir", "anschauen", "study", "learn"}

func groessterCodeblock(t string) string {
	bloecke := codeBlock.FindAllStringSubmatch(t, -1)
	bester := ""
	for _, b := range bloecke {
		if len(b[2]) > len(bester) {
			bester = b[2]
		}
	}
	return bester
}

func enthaeltEins(s string, liste []string) bool {
	l := strings.ToLower(s)
	for _, w := range liste {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// denke beantwortet Chat-, Text- und Code-Anfragen mit allem, was das Gehirn hat.
func denke(art string, verlauf []Msg, recherche string, anhaenge []Anhang, log Logger, teil func(string)) (map[string]any, error) {
	if len(verlauf) > 40 {
		verlauf = verlauf[len(verlauf)-40:]
	}
	for len(verlauf) > 0 && verlauf[0].Role != "user" {
		verlauf = verlauf[1:]
	}
	verlauf = append([]Msg(nil), verlauf...)
	nachricht := letzteNutzerNachricht(verlauf)
	var zusatz, notizen []string
	erg := map[string]any{}

	// 1) Befehle: merk dir ... / vergiss ...
	if ok, rest := istBefehl(nachricht, merkBefehle); ok && rest != "" {
		erinnerungMerken(rest, "sonstiges")
		notizen = append(notizen, "🧠 Gemerkt: "+kurz(rest, 120))
		zusatz = append(zusatz, "Du hast dir eben auf Wunsch des Nutzers gemerkt: \""+rest+"\". Bestätige kurz und freundlich.")
	} else if ok, rest := istBefehl(nachricht, vergissBefehle); ok && rest != "" {
		log("Suche passende Erinnerungen ...")
		weg := vergissPassendes(rest)
		if len(weg) > 0 {
			for _, w := range weg {
				notizen = append(notizen, "🗑️ Vergessen: "+kurz(w, 120))
			}
			zusatz = append(zusatz, "Du hast auf Wunsch des Nutzers diese Erinnerungen gelöscht: "+strings.Join(weg, " | ")+". Bestätige kurz.")
		} else {
			zusatz = append(zusatz, "Der Nutzer wollte, dass du etwas vergisst, aber du hattest dazu nichts gespeichert. Sag das kurz.")
		}
	}

	// 2) Anhänge (Dateien, die der Nutzer zeigt)
	if len(anhaenge) > 0 {
		var sb strings.Builder
		for _, a := range anhaenge {
			if strings.TrimSpace(a.Text) == "" {
				continue
			}
			fmt.Fprintf(&sb, "\n\n[Angehängte Datei: %s]\n```\n%s\n```", a.Name, kurz(a.Text, 30000))
			if a.Speichern {
				wissenSpeichern(a.Name, a.Name, "datei", a.Text)
				notizen = append(notizen, "📚 Ins Wissen gespeichert: "+a.Name)
			}
		}
		verlauf[len(verlauf)-1].Content += sb.String()
	}

	// 3) Links in der Nachricht lesen
	var quellen []Quelle
	recherchiert := false
	if links := linksLesen(nachricht, log); len(links) > 0 {
		var sb strings.Builder
		sb.WriteString("## Inhalt der Links aus der Nachricht des Nutzers\n")
		for _, l := range links {
			fmt.Fprintf(&sb, "\n### %s (%s)\n%s\n", l.Titel, l.URL, l.Text)
			if enthaeltEins(nachricht, lernWoerter) {
				wissenSpeichern(l.Titel, l.URL, "link", l.Text)
				notizen = append(notizen, "📚 Webseite ins Wissen gespeichert: "+kurz(l.Titel, 80))
			}
			quellen = append(quellen, Quelle{Nr: len(quellen) + 1, Titel: l.Titel, URL: l.URL})
		}
		zusatz = append(zusatz, sb.String())
	}

	// 4) Planen: Recherche? Bilder?
	var plan Plan
	if art != "code" && recherche != "aus" {
		log("Überlege ...")
		vorher := ""
		if len(verlauf) >= 3 {
			vorher = verlauf[len(verlauf)-3].Content
		}
		plan = plane(nachricht, vorher)
	}
	if recherche == "an" {
		plan.Recherche = true
	}
	var bilder []WebBild
	bilderFertig := make(chan struct{})
	if plan.Bilder {
		go func() {
			log("Suche passende Bilder: „" + plan.Bildsuche + "“")
			bilder = webBilder(plan.Bildsuche, 4)
			close(bilderFertig)
		}()
	} else {
		close(bilderFertig)
	}
	if plan.Recherche {
		frage := nachricht
		if len([]rune(frage)) < 40 && len(verlauf) >= 3 {
			frage = kurz(verlauf[len(verlauf)-3].Content, 200) + " → " + frage
		}
		if q, err := recherchiereMit(frage, plan.Suchen, log); err == nil {
			for i := range q {
				q[i].Nr = len(quellen) + 1
				quellen = append(quellen, q[i])
			}
			zusatz = append(zusatz, quellenText(q))
			recherchiert = true
		} else {
			log("! Recherche ging nicht: " + err.Error())
		}
	}
	<-bilderFertig
	if len(bilder) > 0 {
		zusatz = append(zusatz, fmt.Sprintf("Die App zeigt dem Nutzer zu deiner Antwort %d passende Fotos an. Du musst sie nicht beschreiben oder verlinken.", len(bilder)))
	}

	// 5) Antworten
	basis, maxTok := chatSystem, 4096
	switch art {
	case "text":
		basis, maxTok = scriptSystem, 8000
	case "code":
		basis, maxTok = codeSystem, 12000
	}
	log("Schreibe Antwort ...")
	txt, err := frageStream(verlauf, baueSystem(basis, nachricht, zusatz...), maxTok, teil)
	if err != nil {
		return nil, err
	}

	// 6) Code selbst kontrollieren
	if art == "code" && !cfg.CodeKontrolleAus && strings.Contains(txt, "```") {
		log("Prüfe den Code auf Fehler ...")
		pruef := append(append([]Msg(nil), verlauf...), Msg{"assistant", txt},
			Msg{"user", "Prüfe deine Antwort oben streng wie ein Senior-Entwickler: Syntaxfehler, Logikfehler, falsche oder veraltete APIs, " +
				"fehlende Teile, Sicherheitslücken. Wenn alles korrekt ist, antworte NUR mit dem Wort OK. " +
				"Sonst antworte mit der KOMPLETTEN verbesserten Antwort im gleichen Format (Erklärung, ein Codeblock, Einfüge-Hinweis)."})
		if besser, err := frage(pruef, baueSystem(codeSystem, nachricht), maxTok); err == nil {
			b := strings.TrimSpace(besser)
			alt, neu := groessterCodeblock(txt), groessterCodeblock(b)
			if !strings.HasPrefix(strings.ToUpper(b), "OK") && neu != "" && alt != "" && len(neu) > len(alt)*6/10 && neu != alt {
				txt = strings.Replace(txt, alt, neu, 1) // nur den Code austauschen, Erklärung bleibt
				log("Fehler gefunden und verbessert")
			} else {
				log("Code ist in Ordnung")
			}
		}
	}

	// 7) Lernen
	if recherchiert {
		var sb strings.Builder
		sb.WriteString(txt + "\n\nQuellen:\n")
		for _, q := range quellen {
			fmt.Fprintf(&sb, "[%d] %s – %s\n", q.Nr, q.Titel, q.URL)
		}
		wissenSpeichern("Recherche: "+kurz(nachricht, 100), "", "recherche", "Stand "+heuteText()+"\nFrage: "+nachricht+"\n\n"+sb.String())
		notizen = append(notizen, "📚 Recherche ins Wissen übernommen")
	}
	go lerneAusNachricht(nachricht, txt)

	erg["text"] = txt
	erg["gehirn"] = anbieterNamen[letzterAnbieter]
	if len(quellen) > 0 {
		erg["quellen"] = quellen
	}
	if len(notizen) > 0 {
		erg["notizen"] = notizen
	}
	if len(bilder) > 0 {
		erg["bilder"] = bilder
	}
	return erg, nil
}

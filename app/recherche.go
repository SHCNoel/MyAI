package main

// Recherche: sucht im Internet (ohne Key), liest die besten Seiten und gibt Quellen zurück.

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type Quelle struct {
	Nr         int    `json:"nr"`
	Titel      string `json:"titel"`
	URL        string `json:"url"`
	Ausschnitt string `json:"ausschnitt"`
	Text       string `json:"-"`
}

type Treffer struct{ Titel, URL, Snippet string }

func umgebung(name, standard string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return standard
}

var (
	reTag       = regexp.MustCompile(`(?s)<[^>]+>`)
	reLeer      = regexp.MustCompile(`[ \t\r\f\v]+`)
	reZeilen    = regexp.MustCompile(`\n{3,}`)
	reKommentar = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTitel     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reBlock     = regexp.MustCompile(`(?is)<(p|h1|h2|h3|h4|li|blockquote|pre|td|dd)(?:\s[^>]*)?>(.*?)</(?:p|h1|h2|h3|h4|li|blockquote|pre|td|dd)>`)
	weg         []*regexp.Regexp
)

func init() {
	for _, t := range []string{"script", "style", "noscript", "svg", "nav", "header", "footer", "form", "aside", "iframe", "select", "button"} {
		weg = append(weg, regexp.MustCompile(`(?is)<`+t+`(?:\s[^>]*)?>.*?</`+t+`>`))
	}
}

func ohneTags(s string) string {
	s = reTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reLeer.ReplaceAllString(s, " "))
}

// htmlZuText holt den lesbaren Haupttext aus einer Webseite.
func htmlZuText(h string) string {
	h = reKommentar.ReplaceAllString(h, "")
	for _, r := range weg {
		h = r.ReplaceAllString(h, " ")
	}
	var teile []string
	gesehen := map[string]bool{}
	for _, m := range reBlock.FindAllStringSubmatch(h, -1) {
		t := ohneTags(m[2])
		tag := strings.ToLower(m[1])
		if len([]rune(t)) < 25 && !strings.HasPrefix(tag, "h") {
			continue
		}
		if t == "" || gesehen[t] {
			continue
		}
		gesehen[t] = true
		if strings.HasPrefix(tag, "h") {
			t = "## " + t
		} else if tag == "li" {
			t = "- " + t
		}
		teile = append(teile, t)
	}
	text := strings.Join(teile, "\n")
	if len([]rune(text)) < 400 {
		text = ohneTags(strings.ReplaceAll(h, "<br", "\n<br"))
	}
	return strings.TrimSpace(reZeilen.ReplaceAllString(text, "\n\n"))
}

func seiteHolen(u string, timeout time.Duration) (string, string, error) {
	a, err := httpAnfrage("GET", u, map[string]string{"User-Agent": browserUA, "Accept-Language": "de-CH,de;q=0.9,en;q=0.8", "Accept": "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5"}, nil, timeout)
	if err != nil {
		return "", "", err
	}
	if a.Status != 200 {
		return "", "", fmt.Errorf("HTTP %d", a.Status)
	}
	if len(a.Daten) > 4<<20 {
		a.Daten = a.Daten[:4<<20]
	}
	return string(a.Daten), a.Typ, nil
}

// ---------------- Suchmaschinen ----------------

var (
	reDDGLink    = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*>.*?</a>`)
	reDDGSnippet = regexp.MustCompile(`(?s)class="result__snippet"[^>]*>(.*?)</(?:a|div)>`)
	reHref       = regexp.MustCompile(`href=["']([^"']+)["']`)
	reLiteLink   = regexp.MustCompile(`(?s)<a[^>]*class=['"]result-link['"][^>]*>.*?</a>`)
	reLiteSnip   = regexp.MustCompile(`(?s)class=['"]result-snippet['"][^>]*>(.*?)</td>`)
)

func ddgZiel(href string) string {
	href = html.UnescapeString(href)
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	if u, err := url.Parse(href); err == nil {
		if z := u.Query().Get("uddg"); z != "" {
			return z
		}
	}
	return href
}

func trefferAus(links []string, snippets [][]string) []Treffer {
	var r []Treffer
	for i, l := range links {
		h := reHref.FindStringSubmatch(l)
		if h == nil {
			continue
		}
		ziel := ddgZiel(h[1])
		if !strings.HasPrefix(ziel, "http") || strings.Contains(ziel, "duckduckgo.com/y.js") || strings.Contains(ziel, "ad_provider") {
			continue
		}
		t := Treffer{Titel: ohneTags(l), URL: ziel}
		if i < len(snippets) {
			t.Snippet = ohneTags(snippets[i][1])
		}
		r = append(r, t)
	}
	return r
}

func sucheDDG(q string) ([]Treffer, error) {
	seite, _, err := seiteHolen(umgebung("KISTUDIO_DDG_URL", "https://html.duckduckgo.com")+"/html/?kl=ch-de&q="+url.QueryEscape(q), 20*time.Second)
	if err == nil {
		if r := trefferAus(reDDGLink.FindAllString(seite, 10), reDDGSnippet.FindAllStringSubmatch(seite, 10)); len(r) > 0 {
			return r, nil
		}
	}
	seite, _, err2 := seiteHolen(umgebung("KISTUDIO_DDG_LITE_URL", "https://lite.duckduckgo.com")+"/lite/?kl=ch-de&q="+url.QueryEscape(q), 20*time.Second)
	if err2 == nil {
		if r := trefferAus(reLiteLink.FindAllString(seite, 10), reLiteSnip.FindAllStringSubmatch(seite, 10)); len(r) > 0 {
			return r, nil
		}
	}
	if err == nil {
		err = errors.New("keine Treffer")
	}
	return nil, err
}

func wikiBasis(sprache string) string {
	return umgebung("KISTUDIO_WIKI_URL", "https://"+sprache+".wikipedia.org")
}

func sucheWikipedia(q, sprache string) ([]Treffer, error) {
	a, err := httpAnfrage("GET", wikiBasis(sprache)+"/w/api.php?action=query&list=search&format=json&utf8=1&srlimit=3&srsearch="+url.QueryEscape(q),
		map[string]string{"User-Agent": "KI-Studio/" + VERSION + " (private Desktop-App)"}, nil, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var r struct {
		Query struct {
			Search []struct{ Title, Snippet string }
		}
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return nil, err
	}
	var t []Treffer
	for _, s := range r.Query.Search {
		t = append(t, Treffer{s.Title + " – Wikipedia", "https://" + sprache + ".wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(s.Title, " ", "_")), ohneTags(s.Snippet)})
	}
	return t, nil
}

func wikiArtikel(u string) (string, string, error) {
	p, err := url.Parse(u)
	if err != nil {
		return "", "", err
	}
	sprache := strings.SplitN(p.Hostname(), ".", 2)[0]
	titel := strings.ReplaceAll(strings.TrimPrefix(p.Path, "/wiki/"), "_", " ")
	a, err := httpAnfrage("GET", wikiBasis(sprache)+"/w/api.php?action=query&prop=extracts&explaintext=1&format=json&utf8=1&redirects=1&titles="+url.QueryEscape(titel),
		map[string]string{"User-Agent": "KI-Studio/" + VERSION + " (private Desktop-App)"}, nil, 20*time.Second)
	if err != nil {
		return "", "", err
	}
	var r struct {
		Query struct {
			Pages map[string]struct{ Title, Extract string }
		}
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return "", "", err
	}
	for _, s := range r.Query.Pages {
		if s.Extract != "" {
			return s.Title + " – Wikipedia", s.Extract, nil
		}
	}
	return "", "", errors.New("Artikel leer")
}

// seiteLesen liest eine Seite als Text (Wikipedia über die saubere Schnittstelle).
func seiteLesen(u string) (string, string, error) {
	if strings.Contains(u, ".wikipedia.org/wiki/") {
		if t, txt, err := wikiArtikel(u); err == nil {
			return t, txt, nil
		}
	}
	seite, typ, err := seiteHolen(u, 20*time.Second)
	if err != nil {
		return "", "", err
	}
	titel := u
	if m := reTitel.FindStringSubmatch(seite); m != nil {
		titel = ohneTags(m[1])
	}
	if strings.Contains(typ, "html") || strings.Contains(seite[:min(len(seite), 500)], "<") {
		return titel, htmlZuText(seite), nil
	}
	return titel, seite, nil
}

func domain(u string) string {
	if p, err := url.Parse(u); err == nil {
		return strings.TrimPrefix(p.Hostname(), "www.")
	}
	return u
}

var unbrauchbar = []string{"youtube.com", "youtu.be", "facebook.com", "instagram.com", "tiktok.com", "x.com", "twitter.com", "pinterest.", "linkedin.com", ".pdf"}

// ---------------- Recherche ----------------

func suchbegriffe(frage string) []string {
	txt, err := frageRoh([]Msg{{"user", "Frage/Thema: " + frage + "\n\nGib 2 bis 3 kurze, gute Websuch-Anfragen (2-6 Wörter), um das zu recherchieren. " +
		"Mische Deutsch und Englisch, wenn Englisch bessere Quellen liefert. Antworte NUR mit JSON: {\"suchen\":[\"...\",\"...\"]}"}},
		"Du bist ein Recherche-Profi.", 200)
	if err == nil {
		var r struct{ Suchen []string }
		if jsonAusText(txt, &r) == nil {
			var gut []string
			for _, s := range r.Suchen {
				if s = strings.TrimSpace(s); s != "" && len(gut) < 3 {
					gut = append(gut, s)
				}
			}
			if len(gut) > 0 {
				return gut
			}
		}
	}
	return []string{kurz(frage, 120)}
}

// recherchiere sucht, liest die besten Seiten und gibt nummerierte Quellen zurück.
func recherchiere(frage string, log Logger) ([]Quelle, error) {
	return recherchiereMit(frage, nil, log)
}

func recherchiereMit(frage string, anfragen []string, log Logger) ([]Quelle, error) {
	if len(anfragen) == 0 {
		log("Überlege, wonach ich suchen soll ...")
		anfragen = suchbegriffe(frage)
	}
	if len(anfragen) > 3 {
		anfragen = anfragen[:3]
	}
	var alle []Treffer
	gesehen := map[string]bool{}
	for _, q := range anfragen {
		log("Suche im Internet: „" + q + "“")
		treffer, err := sucheDDG(q)
		if err != nil || len(treffer) == 0 {
			for _, sp := range []string{"de", "en"} {
				if w, e := sucheWikipedia(q, sp); e == nil && len(w) > 0 {
					treffer = append(treffer, w...)
					break
				}
			}
		}
		n := 0
		for _, t := range treffer {
			schlecht := false
			for _, u := range unbrauchbar {
				if strings.Contains(strings.ToLower(t.URL), u) {
					schlecht = true
				}
			}
			if schlecht || gesehen[t.URL] {
				continue
			}
			gesehen[t.URL] = true
			alle = append(alle, t)
			if n++; n >= 3 {
				break
			}
		}
	}
	if len(alle) == 0 {
		return nil, errors.New("keine Suchergebnisse gefunden (Internet?)")
	}
	if len(alle) > 6 {
		alle = alle[:6]
	}

	quellen := make([]Quelle, len(alle))
	var wg sync.WaitGroup
	for i, t := range alle {
		wg.Add(1)
		go func(i int, t Treffer) {
			defer wg.Done()
			log("Lese: " + domain(t.URL))
			titel, text, err := seiteLesen(t.URL)
			if err != nil || len([]rune(text)) < 150 {
				titel, text = t.Titel, t.Snippet
			}
			if titel == "" {
				titel = t.Titel
			}
			quellen[i] = Quelle{Titel: kurz(titel, 120), URL: t.URL, Text: kurz(text, 3500), Ausschnitt: kurz(t.Snippet, 200)}
		}(i, t)
	}
	wg.Wait()

	var r []Quelle
	for _, q := range quellen {
		if strings.TrimSpace(q.Text) != "" {
			q.Nr = len(r) + 1
			r = append(r, q)
		}
	}
	if len(r) == 0 {
		return nil, errors.New("die gefundenen Seiten konnten nicht gelesen werden")
	}
	log(fmt.Sprintf("%d Quellen gelesen", len(r)))
	return r, nil
}

func quellenText(q []Quelle) string {
	var sb strings.Builder
	sb.WriteString("## Recherche-Ergebnisse aus dem Internet (aktuell abgerufen)\n")
	for _, s := range q {
		fmt.Fprintf(&sb, "\n[%d] %s (%s)\n%s\n", s.Nr, s.Titel, s.URL, s.Text)
	}
	sb.WriteString("\nNutze diese Quellen für deine Antwort und gib bei Fakten die Quellennummer an, z.B. [1] oder [2]. " +
		"Wenn die Quellen etwas nicht beantworten, sag das ehrlich statt zu raten.")
	return sb.String()
}

var recherchenWoerter = []string{"aktuell", "heute", "gestern", "neueste", "neuste", "news", "nachrichten", "2025", "2026", "2027", "preis", "kostet",
	"recherch", "such im", "suche im", "google", "internet", "wetter", "wer ist", "wer war", "wann ", "wie viel", "wieviel", "stimmt es",
	"release", "update", "version", "trend", "statistik", "fakten", "quelle"}

// braucheRecherche entscheidet, ob für eine Frage im Internet gesucht werden sollte.
func braucheRecherche(frage string) bool {
	f := strings.ToLower(frage)
	if len([]rune(f)) < 12 {
		return false
	}
	for _, w := range recherchenWoerter {
		if strings.Contains(f, w) {
			return true
		}
	}
	if !strings.Contains(f, "?") && !regexp.MustCompile(`^(was|wer|wie|wo|wann|warum|welche|gibt es)\b`).MatchString(f) {
		return false
	}
	txt, err := frageRoh([]Msg{{"user", "Nachricht: " + frage + "\n\nBraucht eine gute Antwort aktuelle oder genaue Fakten aus dem Internet " +
		"(Ereignisse, Personen, Zahlen, Produkte, Neuigkeiten)? Allgemeinwissen, Programmieren, Kreatives, Smalltalk = nein. Antworte NUR mit JA oder NEIN."}},
		"Du entscheidest knapp.", 5)
	return err == nil && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(txt)), "JA")
}

var reURL = regexp.MustCompile(`https?://[^\s<>"')\]]+`)

// linksLesen liest Links aus der Nachricht des Nutzers (max. 2).
func linksLesen(text string, log Logger) []Quelle {
	var r []Quelle
	for _, u := range reURL.FindAllString(text, 2) {
		u = strings.TrimRight(u, ".,;:!?")
		log("Lese deinen Link: " + domain(u))
		titel, txt, err := seiteLesen(u)
		if err != nil || strings.TrimSpace(txt) == "" {
			log("! Konnte " + domain(u) + " nicht lesen")
			continue
		}
		r = append(r, Quelle{Titel: kurz(titel, 120), URL: u, Text: kurz(txt, 12000)})
	}
	return r
}

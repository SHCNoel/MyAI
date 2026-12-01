package main

// Bildersuche im Internet (keine KI): damit Antworten gleich passende Fotos zeigen.

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type WebBild struct {
	Bild    string `json:"bild"`
	Vorscha string `json:"vorschau"`
	Titel   string `json:"titel"`
	Quelle  string `json:"quelle"`
}

var reVqd = regexp.MustCompile(`vqd=["']?([0-9-]+)`)

func bilderDDG(q string) ([]WebBild, error) {
	basis := umgebung("KISTUDIO_DDG_BILD_URL", "https://duckduckgo.com")
	seite, _, err := seiteHolen(basis+"/?ia=images&iax=images&q="+url.QueryEscape(q), 20*time.Second)
	if err != nil {
		return nil, err
	}
	m := reVqd.FindStringSubmatch(seite)
	if m == nil {
		return nil, errors.New("kein Such-Schlüssel")
	}
	a, err := httpAnfrage("GET", basis+"/i.js?l=ch-de&o=json&f=,,,,,&p=1&q="+url.QueryEscape(q)+"&vqd="+m[1],
		map[string]string{"User-Agent": browserUA, "Referer": basis + "/", "Accept": "application/json"}, nil, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var r struct {
		Results []struct{ Image, Thumbnail, Title, URL string }
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return nil, err
	}
	var b []WebBild
	for _, x := range r.Results {
		if strings.HasPrefix(x.Image, "http") {
			b = append(b, WebBild{x.Image, x.Thumbnail, x.Title, x.URL})
		}
	}
	return b, nil
}

func bilderCommons(q string) ([]WebBild, error) {
	a, err := httpAnfrage("GET", umgebung("KISTUDIO_COMMONS_URL", "https://commons.wikimedia.org")+
		"/w/api.php?action=query&format=json&generator=search&gsrnamespace=6&gsrlimit=8&prop=imageinfo&iiprop=url&iiurlwidth=800&gsrsearch="+url.QueryEscape(q),
		map[string]string{"User-Agent": "KI-Studio/" + VERSION + " (private Desktop-App)"}, nil, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var r struct {
		Query struct {
			Pages map[string]struct {
				Title     string
				Imageinfo []struct{ Thumburl, Url, Descriptionurl string }
			}
		}
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		return nil, err
	}
	var b []WebBild
	for _, p := range r.Query.Pages {
		if len(p.Imageinfo) == 0 {
			continue
		}
		i := p.Imageinfo[0]
		l := strings.ToLower(i.Url)
		if strings.HasSuffix(l, ".svg") || strings.HasSuffix(l, ".pdf") || strings.HasSuffix(l, ".tif") || strings.HasSuffix(l, ".tiff") {
			continue
		}
		b = append(b, WebBild{i.Thumburl, i.Thumburl, strings.TrimPrefix(p.Title, "File:"), i.Descriptionurl})
	}
	return b, nil
}

// webBilder sucht passende Fotos (DuckDuckGo, sonst Wikimedia Commons).
func webBilder(q string, max int) []WebBild {
	b, err := bilderDDG(q)
	if err != nil || len(b) == 0 {
		b, _ = bilderCommons(q)
	}
	if len(b) > max {
		b = b[:max]
	}
	for i := range b {
		b[i].Vorscha = "/api/bild?u=" + url.QueryEscape(firstNonEmpty(b[i].Vorscha, b[i].Bild))
		b[i].Bild = "/api/bild?u=" + url.QueryEscape(b[i].Bild)
	}
	return b
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// ---------------- Planer ----------------

type Plan struct {
	Recherche bool     `json:"recherche"`
	Suchen    []string `json:"suchen"`
	Bilder    bool     `json:"bilder"`
	Bildsuche string   `json:"bildsuche"`
}

var bildWoerter = []string{"wie sieht", "aussehen", "aussieht", "zeig", "bild von", "bilder von", "foto", "fotos", "picture", "photo", "show me"}

// plane entscheidet in EINEM Schritt: im Internet suchen? Bilder zeigen? Wonach?
func plane(nachricht, kontext string) Plan {
	l := strings.ToLower(nachricht)
	p := Plan{}
	if len([]rune(l)) < 8 {
		return p
	}
	heuristikBild := enthaeltEins(l, bildWoerter)
	heuristikRecherche := enthaeltEins(l, recherchenWoerter)
	prompt := "Nachricht des Nutzers: " + kurz(nachricht, 1500) + "\n"
	if kontext != "" {
		prompt += "Vorher im Gespräch: " + kurz(kontext, 500) + "\n"
	}
	prompt += "\nEntscheide:\n1. recherche: Braucht eine gute Antwort aktuelle oder genaue Fakten aus dem Internet? (Ereignisse, Personen, Zahlen, Produkte, Spiele, Neuigkeiten = ja. Programmieren, Kreatives, Smalltalk, Allgemeinwissen = nein)\n" +
		"2. suchen: 1-3 kurze Websuchen dafür (2-6 Wörter).\n" +
		"3. bilder: Würden Fotos die Antwort besser machen? (Tiere, Orte, Gegenstände, Personen, Essen, Fahrzeuge, \"wie sieht ... aus\" = ja. Code, Mathe, Texte, Smalltalk = nein)\n" +
		"4. bildsuche: Suchbegriff für die Fotos (Englisch, 1-4 Wörter).\n" +
		"Antworte NUR mit JSON: {\"recherche\":true/false,\"suchen\":[\"...\"],\"bilder\":true/false,\"bildsuche\":\"...\"}"
	_ = frageJSON([]Msg{{"user", prompt}}, "Du planst knapp und genau.",
		schemaObjekt(map[string]any{"recherche": sBool, "suchen": sListe, "bilder": sBool, "bildsuche": sText}, "recherche", "suchen", "bilder", "bildsuche"), 200, &p)
	p.Recherche = p.Recherche || heuristikRecherche
	p.Bilder = p.Bilder || heuristikBild
	if p.Bilder && strings.TrimSpace(p.Bildsuche) == "" {
		p.Bildsuche = kurz(nachricht, 80)
	}
	return p
}

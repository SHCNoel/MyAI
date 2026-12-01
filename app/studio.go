package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

func slug(text string, laenge int) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(text) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			sb.WriteRune(r)
		case r == ' ':
			sb.WriteRune('_')
		}
	}
	r := []rune(sb.String())
	if len(r) > laenge {
		r = r[:laenge]
	}
	if len(r) == 0 {
		return "projekt"
	}
	return string(r)
}

func neuerOrdner(name string) string {
	pfad := filepath.Join(ausgabeDir(), time.Now().Format("2006-01-02_15-04-05")+"_"+slug(name, 40))
	_ = os.MkdirAll(pfad, 0o755)
	return pfad
}

func musikFinden() string {
	eintraege, err := os.ReadDir(musikDir())
	if err != nil {
		return ""
	}
	var dateien []string
	for _, e := range eintraege {
		n := strings.ToLower(e.Name())
		if !e.IsDir() && (strings.HasSuffix(n, ".mp3") || strings.HasSuffix(n, ".wav") || strings.HasSuffix(n, ".m4a") || strings.HasSuffix(n, ".ogg")) {
			dateien = append(dateien, filepath.Join(musikDir(), e.Name()))
		}
	}
	if len(dateien) == 0 {
		return ""
	}
	return dateien[rand.IntN(len(dateien))]
}

type VideoErgebnis struct {
	Pfad, Ordner, Titel, Poster string
	Script                      Script
}

func macheVideo(thema string, sekunden int, stil string, hoch bool, sprache, recherche string, log Logger) (VideoErgebnis, error) {
	var leer VideoErgebnis
	if err := ffmpegBereit(log); err != nil {
		return leer, err
	}
	edgeKaputt := false
	w, h := 1280, 720
	if hoch {
		w, h = 720, 1280
	}
	ordner := neuerOrdner(thema)
	teile := filepath.Join(ordner, "teile")
	_ = os.MkdirAll(teile, 0o755)

	fakten := ""
	if recherche != "aus" {
		if q, err := recherchiere("Fakten für ein Video über: "+thema, log); err == nil {
			fakten = quellenText(q) + "\nNutze nur Fakten, die stimmen – am besten aus diesen Quellen (im gesprochenen Text keine [1]-Nummern)."
		} else {
			log("! Recherche ging nicht: " + err.Error())
		}
	}
	log("Schreibe Script ...")
	script, err := videoScript(thema, sekunden, stil, sprache, fakten)
	if err != nil {
		return leer, err
	}
	log(fmt.Sprintf("Script fertig: \"%s\" – %d Szenen  (Gehirn: %s)", script.Titel, len(script.Szenen), anbieterNamen[letzterAnbieter]))
	if d, err := json.MarshalIndent(script, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(ordner, "script.json"), d, 0o644)
	}
	var txt strings.Builder
	txt.WriteString(script.Titel + "\n\n")
	for i, s := range script.Szenen {
		fmt.Fprintf(&txt, "[Szene %d]\n%s\n(Bild: %s)\n\n", i+1, s.Text, s.Bild)
	}
	_ = os.WriteFile(filepath.Join(ordner, "script.txt"), []byte(txt.String()), 0o644)

	seed := rand.IntN(900000) + 1
	var clips, texte []string
	var dauern []float64
	poster := ""
	n := len(script.Szenen)
	for i, sz := range script.Szenen {
		nr := i + 1
		basis := filepath.Join(teile, fmt.Sprintf("szene_%02d", nr))

		log(fmt.Sprintf("Szene %d/%d: Bild malen ...", nr, n))
		bild, anbieter := erstelleBild(sz.Bild+", "+script.Bildstil+", no text", basis, w, h, seed+nr, log)
		if anbieter == "platzhalter" {
			log("! Kein Bild-Generator erreichbar – Platzhalter benutzt")
		}
		if poster == "" {
			poster = bild
		}

		log(fmt.Sprintf("Szene %d/%d: Stimme aufnehmen ...", nr, n))
		ton, err := sprich(sz.Text, basis, &edgeKaputt)
		if err != nil {
			log("! Stimme ging nicht: " + kurz(err.Error(), 300))
			ton = basis + "_stumm.wav"
			if err := stille(ton, max(2.5, float64(len(strings.Fields(sz.Text)))/2.3)); err != nil {
				return leer, err
			}
		}

		log(fmt.Sprintf("Szene %d/%d: Clip schneiden ...", nr, n))
		clip := basis + ".mp4"
		d, err := szeneClip(bild, ton, clip, w, h, nr)
		if err != nil {
			return leer, err
		}
		clips = append(clips, clip)
		dauern = append(dauern, d)
		texte = append(texte, sz.Text)
	}

	log("Füge alles zusammen ...")
	roh := filepath.Join(ordner, "_roh.mp4")
	if err := zusammenfuegen(clips, roh); err != nil {
		return leer, err
	}
	defer os.Remove(roh)
	aktuell := roh

	if musik := musikFinden(); musik != "" {
		log("Musik drunter: " + filepath.Base(musik))
		mm := filepath.Join(ordner, "_musik.mp4")
		if err := musikDrunter(aktuell, musik, mm); err == nil {
			aktuell = mm
			defer os.Remove(mm)
		} else {
			log("! Musik ging nicht: " + kurz(err.Error(), 200))
		}
	}

	proZeile := 6
	if hoch {
		proZeile = 3
	}
	stuecke := untertitelStuecke(texte, dauern, proZeile)
	srt := filepath.Join(ordner, "untertitel.srt")
	_ = schreibeSRT(stuecke, srt)
	final := filepath.Join(ordner, slug(script.Titel, 60)+".mp4")
	log("Untertitel ...")
	art := untertitelRein(aktuell, ordner, stuecke, srt, final, hoch, log)
	log("Untertitel " + art)
	return VideoErgebnis{final, ordner, script.Titel, poster, script}, nil
}

func macheBilder(beschreibung string, anzahl int, hoch, verbessern bool, log Logger) (string, []string, string, error) {
	w, h := 1344, 768
	if hoch {
		w, h = 768, 1344
	}
	prompt := beschreibung
	if verbessern {
		prompt = bildPromptVerbessern(beschreibung)
	}
	log("Prompt: " + prompt)
	ordner := neuerOrdner("bild_" + beschreibung)
	var pfade []string
	for i := 1; i <= anzahl; i++ {
		log(fmt.Sprintf("Bild %d/%d malen ...", i, anzahl))
		p, anbieter := erstelleBild(prompt, filepath.Join(ordner, fmt.Sprintf("bild_%d", i)), w, h, rand.IntN(900000)+1, log)
		if anbieter == "platzhalter" {
			log("! Kein Bild-Generator erreichbar – Platzhalter gespeichert")
		}
		pfade = append(pfade, p)
	}
	_ = os.WriteFile(filepath.Join(ordner, "prompt.txt"), []byte(prompt), 0o644)
	return ordner, pfade, prompt, nil
}

var endungen = map[string]string{
	"lua": ".lua", "luau": ".lua", "python": ".py", "py": ".py", "javascript": ".js", "js": ".js",
	"typescript": ".ts", "ts": ".ts", "html": ".html", "css": ".css", "csharp": ".cs", "cs": ".cs",
	"c#": ".cs", "cpp": ".cpp", "c++": ".cpp", "c": ".c", "java": ".java", "json": ".json", "bat": ".bat",
	"batch": ".bat", "powershell": ".ps1", "bash": ".sh", "sh": ".sh", "gdscript": ".gd", "sql": ".sql", "go": ".go",
}

var codeBlock = regexp.MustCompile("(?s)```([\\w#+\\-]*)[ \\t]*\\r?\\n(.*?)```")

func codeSpeichern(antwort, name, ordner string) string {
	bloecke := codeBlock.FindAllStringSubmatch(antwort, -1)
	if len(bloecke) == 0 {
		return ""
	}
	bester := bloecke[0]
	for _, b := range bloecke {
		if len(b[2]) > len(bester[2]) {
			bester = b
		}
	}
	end, ok := endungen[strings.ToLower(bester[1])]
	if !ok {
		end = ".txt"
	}
	pfad := filepath.Join(ordner, slug(name, 40)+end)
	if os.WriteFile(pfad, []byte(strings.TrimRight(bester[2], " \r\n\t")+"\n"), 0o644) != nil {
		return ""
	}
	return pfad
}

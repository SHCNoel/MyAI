package main

import (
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

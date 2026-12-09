package main

// Lokal: alle KI-Teile laufen auf dem PC des Nutzers – ohne fremde KI-Dienste und ohne Keys.
//   Gehirn  = Ollama (portable) + Qwen3
//   Stimme  = Piper + Thorsten-Stimme
//   Bilder  = stable-diffusion.cpp + SD-Turbo
//   Schnitt = ffmpeg

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

func toolsDir() string {
	d := filepath.Join(appDir, "tools")
	if cfg.KIOrdner != "" {
		d = cfg.KIOrdner
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

func existiert(p string) bool { _, err := os.Stat(p); return err == nil }

// entpacke packt ein ZIP aus (geschützt gegen kaputte Pfade).
func entpacke(zipPfad, ziel string, log Logger) error {
	zr, err := zip.OpenReader(zipPfad)
	if err != nil {
		return err
	}
	defer zr.Close()
	ziel, _ = filepath.Abs(ziel)
	for i, f := range zr.File {
		p := filepath.Join(ziel, filepath.FromSlash(f.Name))
		if !innerhalb(ziel, p) && p != ziel {
			continue
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(p, 0o755)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(p)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
		if log != nil && len(zr.File) > 40 && i%(len(zr.File)/4) == 0 {
			log(fmt.Sprintf("Entpacke ... %d%%", i*100/len(zr.File)))
		}
	}
	return nil
}

func ladeUndEntpacke(url, ziel string, log Logger) error {
	h := 0
	for _, c := range url {
		h = h*31 + int(c)
	}
	tmp := filepath.Join(toolsDir(), fmt.Sprintf("_download_%x.zip", uint32(h)))
	if !existiert(tmp) {
		if err := herunterladen(url, tmp, log); err != nil {
			return err // .part bleibt liegen -> beim nächsten Mal wird fortgesetzt
		}
	}
	if err := entpacke(tmp, ziel, log); err != nil {
		os.Remove(tmp) // kaputtes ZIP -> nächstes Mal neu laden
		return err
	}
	os.Remove(tmp)
	return nil
}

func findeDatei(dir string, namen ...string) string {
	var gefunden string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || gefunden != "" || d.IsDir() {
			return nil
		}
		for _, n := range namen {
			if strings.EqualFold(d.Name(), n) {
				gefunden = p
			}
		}
		return nil
	})
	return gefunden
}

// ---------------- Hardware ----------------

type Hardware struct {
	RAM    float64  `json:"ram_gb"`
	GPUs   []string `json:"gpus"`
	Grafik bool     `json:"grafikkarte"` // echte Grafikkarte (Nvidia/AMD/Intel Arc)
}

var (
	hwMu    sync.Mutex
	hwCache *Hardware
)

func hardware() Hardware {
	hwMu.Lock()
	defer hwMu.Unlock()
	if hwCache != nil {
		return *hwCache
	}
	h := Hardware{RAM: arbeitsspeicherGB()}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("powershell", "-NoProfile", "-Command", "Get-CimInstance Win32_VideoController | Select-Object -ExpandProperty Name")
		versteckeFenster(cmd)
		if out, err := cmd.Output(); err == nil {
			for _, z := range strings.Split(string(out), "\n") {
				if z = strings.TrimSpace(z); z != "" {
					h.GPUs = append(h.GPUs, z)
					l := strings.ToLower(z)
					if strings.Contains(l, "nvidia") || strings.Contains(l, "geforce") || strings.Contains(l, "radeon") || strings.Contains(l, "arc") || strings.Contains(l, "rtx") {
						h.Grafik = true
					}
				}
			}
		}
	}
	hwCache = &h
	return h
}

// ---------------- Gehirn: Ollama ----------------

const eigenerOllamaPort = "127.0.0.1:11435"

var (
	ollamaMu   sync.Mutex
	ollamaProz *exec.Cmd
	ollamaAdr  string // aktive Adresse
)

func ollamaDir() string { return filepath.Join(toolsDir(), "ollama") }

func ollamaExe() string {
	if p := filepath.Join(ollamaDir(), "ollama.exe"); existiert(p) {
		return p
	}
	if p := filepath.Join(ollamaDir(), "ollama"); existiert(p) {
		return p
	}
	return ""
}

func ollamaURL() string {
	ollamaMu.Lock()
	defer ollamaMu.Unlock()
	if ollamaAdr != "" {
		return ollamaAdr
	}
	return cfg.OllamaURL
}

func antwortet(adr string) bool {
	a, err := httpAnfrage("GET", adr+"/api/tags", nil, nil, 2*time.Second)
	return err == nil && a.Status == 200
}

func ollamaModelle(adr string) []string {
	a, err := httpAnfrage("GET", adr+"/api/tags", nil, nil, 3*time.Second)
	if err != nil || a.Status != 200 {
		return nil
	}
	var r struct{ Models []struct{ Name string } }
	_ = json.Unmarshal(a.Daten, &r)
	var n []string
	for _, m := range r.Models {
		n = append(n, m.Name)
	}
	return n
}

func hatModell(liste []string, m string) bool {
	for _, x := range liste {
		if x == m || strings.TrimSuffix(x, ":latest") == m {
			return true
		}
	}
	return false
}

// ollamaStarten sorgt dafür, dass ein Gehirn läuft (eigenes, oder ein schon installiertes Ollama).
func ollamaStarten() error {
	if adr := os.Getenv("KISTUDIO_OLLAMA_URL"); adr != "" { // für Tests
		ollamaMu.Lock()
		ollamaAdr = adr
		ollamaMu.Unlock()
		return nil
	}
	ollamaMu.Lock()
	defer ollamaMu.Unlock()
	eigen := "http://" + eigenerOllamaPort
	if ollamaAdr != "" && antwortet(ollamaAdr) {
		return nil
	}
	if antwortet(eigen) {
		ollamaAdr = eigen
		return nil
	}
	exe := ollamaExe()
	if exe == "" {
		// Schon installiertes Ollama auf dem PC benutzen, wenn es das Modell hat
		if antwortet("http://127.0.0.1:11434") && hatModell(ollamaModelle("http://127.0.0.1:11434"), cfg.OllamaModell) {
			ollamaAdr = "http://127.0.0.1:11434"
			return nil
		}
		return errors.New("das Gehirn ist noch nicht eingerichtet – klick auf „Einrichtung“")
	}
	modelle := filepath.Join(ollamaDir(), "models")
	_ = os.MkdirAll(modelle, 0o755)
	cmd := exec.Command(exe, "serve")
	cmd.Env = append(os.Environ(), "OLLAMA_HOST="+eigenerOllamaPort, "OLLAMA_MODELS="+modelle, "OLLAMA_KEEP_ALIVE=30m")
	cmd.Dir = ollamaDir()
	versteckeFenster(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Gehirn startet nicht: %w", err)
	}
	ollamaProz = cmd
	go func() { _ = cmd.Wait() }()
	for i := 0; i < 60; i++ {
		if antwortet(eigen) {
			ollamaAdr = eigen
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("das Gehirn startet nicht (Ollama antwortet nicht)")
}

func ollamaStoppen() {
	ollamaMu.Lock()
	defer ollamaMu.Unlock()
	if ollamaProz != nil && ollamaProz.Process != nil {
		_ = ollamaProz.Process.Kill()
	}
}

func ollamaLaeuft() bool { return antwortet(ollamaURL()) }

func waehleModell() (string, string) {
	if m := os.Getenv("KISTUDIO_MODELL"); m != "" {
		return m, "Modell fest eingestellt: " + m
	}
	gb := hardware().RAM
	switch {
	case gb >= 15:
		return "qwen3:8b", fmt.Sprintf("%.0f GB Arbeitsspeicher → grosses Gehirn (qwen3:8b, ca. 5 GB)", gb)
	case gb >= 7:
		return "qwen3:4b", fmt.Sprintf("%.0f GB Arbeitsspeicher → mittleres Gehirn (qwen3:4b, ca. 2.5 GB)", gb)
	default:
		return "qwen3:1.7b", fmt.Sprintf("%.0f GB Arbeitsspeicher → kleines Gehirn (qwen3:1.7b, ca. 1.4 GB)", gb)
	}
}

func gehirnBereit() bool {
	if os.Getenv("KISTUDIO_OLLAMA_URL") != "" {
		return true
	}
	if ollamaExe() == "" {
		return antwortet("http://127.0.0.1:11434") && hatModell(ollamaModelle("http://127.0.0.1:11434"), cfg.OllamaModell)
	}
	return existiert(filepath.Join(ollamaDir(), ".modell-"+strings.ReplaceAll(cfg.OllamaModell, ":", "_")))
}

func gehirnEinrichten(log Logger) error {
	if ollamaExe() == "" {
		if runtime.GOOS != "windows" {
			return errors.New("automatische Einrichtung gibt es nur unter Windows")
		}
		log("Lade das Gehirn-Programm (Ollama, einmalig ca. 1–2 GB) ...")
		if err := ladeUndEntpacke("https://github.com/ollama/ollama/releases/latest/download/ollama-windows-amd64.zip", ollamaDir(), log); err != nil {
			return fmt.Errorf("Ollama-Download: %w", err)
		}
		if ollamaExe() == "" {
			return errors.New("ollama.exe fehlt nach dem Entpacken – vermutlich hat ein Virenscanner sie blockiert. Bitte in Windows-Sicherheit → Schutzverlauf prüfen und „Zulassen“ wählen, dann nochmal einrichten")
		}
	}
	modell, grund := waehleModell()
	log(grund)
	cfg.OllamaModell = modell
	speichereConfig()
	ollamaMu.Lock()
	ollamaAdr = ""
	ollamaMu.Unlock()
	log("Starte das Gehirn ...")
	if err := ollamaStarten(); err != nil {
		return err
	}
	if !hatModell(ollamaModelle(ollamaURL()), modell) {
		log("Lade das KI-Modell " + modell + " (einmalig) ...")
		if err := ollamaPull(modell, log); err != nil {
			return err
		}
	}
	_ = os.WriteFile(filepath.Join(ollamaDir(), ".modell-"+strings.ReplaceAll(modell, ":", "_")), []byte(time.Now().String()), 0o644)
	log("Teste das Gehirn ...")
	a, err := frageText("Sag in einem kurzen Satz auf Deutsch Hallo.", "", 60)
	if err != nil {
		return fmt.Errorf("Gehirn-Test fehlgeschlagen: %w", err)
	}
	log("Gehirn sagt: „" + kurz(strings.TrimSpace(a), 80) + "“")
	return nil
}

// ---------------- Stimme: Piper ----------------

type PiperStimme struct {
	ID, Name, Pfad string
}

var piperStimmen = []PiperStimme{
	{"de_DE-thorsten-high", "Thorsten (Deutsch, männlich, beste Qualität)", "de/de_DE/thorsten/high"},
	{"de_DE-thorsten_emotional-medium", "Thorsten emotional (Deutsch, männlich)", "de/de_DE/thorsten_emotional/medium"},
	{"de_DE-kerstin-low", "Kerstin (Deutsch, weiblich)", "de/de_DE/kerstin/low"},
	{"de_DE-ramona-low", "Ramona (Deutsch, weiblich)", "de/de_DE/ramona/low"},
	{"en_US-ryan-high", "Ryan (Englisch, männlich)", "en/en_US/ryan/high"},
	{"en_US-lessac-high", "Lessac (Englisch, weiblich)", "en/en_US/lessac/high"},
}

func piperDir() string { return filepath.Join(toolsDir(), "piper") }
func piperExe() string {
	if p := findeDatei(piperDir(), "piper.exe"); p != "" {
		return p
	}
	if p, err := exec.LookPath("piper"); err == nil && os.Getenv("KISTUDIO_TEST") != "" {
		return p
	}
	return ""
}

func stimmenDatei(id string) string { return filepath.Join(piperDir(), "stimmen", id+".onnx") }

func aktuelleStimme() PiperStimme {
	for _, s := range piperStimmen {
		if s.ID == cfg.Stimme {
			return s
		}
	}
	return piperStimmen[0]
}

func stimmeBereit() bool {
	return piperExe() != "" && existiert(stimmenDatei(aktuelleStimme().ID)) && existiert(stimmenDatei(aktuelleStimme().ID)+".json")
}

func stimmeEinrichten(log Logger) error {
	if piperExe() == "" {
		if runtime.GOOS != "windows" {
			return errors.New("automatische Einrichtung gibt es nur unter Windows")
		}
		log("Lade das Stimmen-Programm (Piper, ca. 20 MB) ...")
		if err := ladeUndEntpacke("https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_windows_amd64.zip", piperDir(), log); err != nil {
			return fmt.Errorf("Piper-Download: %w", err)
		}
	}
	s := aktuelleStimme()
	if !existiert(stimmenDatei(s.ID)) || !existiert(stimmenDatei(s.ID)+".json") {
		log("Lade die Stimme „" + s.Name + "“ ...")
		_ = os.MkdirAll(filepath.Dir(stimmenDatei(s.ID)), 0o755)
		basis := "https://huggingface.co/rhasspy/piper-voices/resolve/v1.0.0/" + s.Pfad + "/" + s.ID + ".onnx"
		if err := herunterladen(basis+".json", stimmenDatei(s.ID)+".json", nil); err != nil {
			return fmt.Errorf("Stimmen-Download: %w", err)
		}
		if err := herunterladen(basis, stimmenDatei(s.ID), log); err != nil {
			return fmt.Errorf("Stimmen-Download: %w", err)
		}
	}
	log("Teste die Stimme ...")
	tmp, _ := os.MkdirTemp("", "kistimme")
	defer os.RemoveAll(tmp)
	if _, err := piperSprich([]string{"Hallo, ich bin deine KI."}, tmp); err != nil {
		return fmt.Errorf("Stimmen-Test: %w", err)
	}
	return nil
}

// piperSprich spricht mehrere Sätze in einem Durchgang und gibt pro Satz eine WAV-Datei zurück.
func piperSprich(saetze []string, ordner string) ([]string, error) {
	exe := piperExe()
	if exe == "" {
		return nil, errors.New("Stimme ist noch nicht eingerichtet")
	}
	s := aktuelleStimme()
	tempo := 1.0
	if t := strings.TrimSuffix(strings.TrimPrefix(cfg.SprechTempo, "+"), "%"); t != "" {
		var p float64
		if _, err := fmt.Sscanf(t, "%f", &p); err == nil {
			tempo = 1 / (1 + p/100)
		}
	}
	var eingabe strings.Builder
	var pfade []string
	for i, satz := range saetze {
		p, _ := filepath.Abs(filepath.Join(ordner, fmt.Sprintf("satz_%03d.wav", i)))
		pfade = append(pfade, p)
		zeile, _ := json.Marshal(map[string]any{"text": satz, "output_file": p})
		eingabe.Write(zeile)
		eingabe.WriteByte('\n')
	}
	cmd := exec.Command(exe, "--model", stimmenDatei(s.ID), "--json-input",
		"--length_scale", fmt.Sprintf("%.3f", tempo), "--noise_scale", "0.6", "--noise_w", "0.75", "--sentence_silence", "0.15")
	cmd.Dir = filepath.Dir(exe)
	cmd.Stdin = strings.NewReader(eingabe.String())
	versteckeFenster(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("Piper: %v %s", err, kurz(letzte(string(out), 300), 300))
	}
	for _, p := range pfade {
		if st, err := os.Stat(p); err != nil || st.Size() < 500 {
			return nil, errors.New("Piper hat keine Audiodatei erzeugt")
		}
	}
	return pfade, nil
}

// ---------------- Bilder: stable-diffusion.cpp ----------------

func sdDir() string    { return filepath.Join(toolsDir(), "sd") }
func sdModell() string { return filepath.Join(sdDir(), "modelle", "sd_turbo.gguf") }
func sdExe(art string) string {
	return findeDatei(filepath.Join(sdDir(), art), "sd-cli.exe", "sd.exe", "sd-cli", "sd")
}

func bilderBereit() bool {
	if os.Getenv("KISTUDIO_SD_URL") != "" {
		return true
	}
	return existiert(sdModell()) && (sdExe("cpu") != "" || sdExe("vulkan") != "")
}

func bilderEinrichten(log Logger) error {
	if runtime.GOOS != "windows" {
		return errors.New("automatische Einrichtung gibt es nur unter Windows")
	}
	if sdExe("cpu") == "" || (hardware().Grafik && sdExe("vulkan") == "") {
		log("Suche die neueste Version des Bild-Programms ...")
		a, err := httpAnfrage("GET", "https://api.github.com/repos/leejet/stable-diffusion.cpp/releases/latest", nil, nil, 30*time.Second)
		if err != nil || a.Status != 200 {
			return fmt.Errorf("Bild-Programm nicht gefunden (%v)", err)
		}
		var r struct {
			Assets []struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
			}
		}
		_ = json.Unmarshal(a.Daten, &r)
		var namen []string
		for _, as := range r.Assets {
			namen = append(namen, as.Name)
		}
		windows := func(n string) bool {
			n = strings.ToLower(n)
			return (strings.HasSuffix(n, ".zip")) && (strings.Contains(n, "win") || strings.Contains(n, "windows")) &&
				(strings.Contains(n, "x64") || strings.Contains(n, "amd64") || strings.Contains(n, "x86_64")) && !strings.Contains(n, "arm")
		}
		gpuWort := []string{"cuda", "vulkan", "rocm", "hip", "sycl", "opencl", "metal", "cudart"}
		suche := func(teile ...string) string {
			for _, as := range r.Assets {
				n := strings.ToLower(as.Name)
				ok := windows(n)
				for _, t := range teile {
					if t == "cpu" {
						for _, g := range gpuWort {
							if strings.Contains(n, g) {
								ok = false
							}
						}
					} else {
						ok = ok && strings.Contains(n, t)
					}
				}
				if ok {
					return as.URL
				}
			}
			return ""
		}
		if sdExe("cpu") == "" {
			u := suche("cpu", "avx2")
			if u == "" {
				u = suche("cpu", "avx")
			}
			if u == "" {
				u = suche("cpu")
			}
			if u == "" {
				return fmt.Errorf("keine passende Windows-Version des Bild-Programms gefunden (Dateien: %s)", strings.Join(namen, ", "))
			}
			log("Lade das Bild-Programm (CPU-Version) ...")
			if err := ladeUndEntpacke(u, filepath.Join(sdDir(), "cpu"), log); err != nil {
				return err
			}
		}
		if hardware().Grafik && sdExe("vulkan") == "" {
			if u := suche("vulkan"); u != "" {
				log("Lade das Bild-Programm (Grafikkarten-Version) ...")
				if err := ladeUndEntpacke(u, filepath.Join(sdDir(), "vulkan"), log); err != nil {
					log("! Grafikkarten-Version ging nicht, nehme CPU-Version: " + kurzerFehler(err))
				}
			}
		}
	}
	if !existiert(sdModell()) {
		log("Lade das Bild-Modell (SD-Turbo, einmalig ca. 2 GB) ...")
		_ = os.MkdirAll(filepath.Dir(sdModell()), 0o755)
		if err := herunterladen("https://huggingface.co/Green-Sky/SD-Turbo-GGUF/resolve/main/sd_turbo-f16-q8_0.gguf", sdModell(), log); err != nil {
			return fmt.Errorf("Bild-Modell: %w", err)
		}
	}
	log("Teste die Bild-KI (das erste Bild dauert etwas) ...")
	tmp, _ := os.MkdirTemp("", "kibild")
	defer os.RemoveAll(tmp)
	if _, err := bildLokal("a cute red fox in a forest, photo", filepath.Join(tmp, "t"), 512, 512, 7, log); err != nil {
		return fmt.Errorf("Bild-Test: %w", err)
	}
	return nil
}

var (
	sdMu      sync.Mutex
	sdArtGeht string // "vulkan" oder "cpu", sobald bekannt
)

// bildLokal malt ein Bild mit stable-diffusion.cpp.
func bildLokal(prompt, basis string, w, h, seed int, log Logger) (string, error) {
	sdMu.Lock() // immer nur ein Bild gleichzeitig (Speicher)
	defer sdMu.Unlock()
	// SD-Turbo arbeitet am besten um 512 Pixel; Seiten auf Vielfache von 64
	faktor := 640.0 / float64(max(w, h))
	if max(w, h) <= 640 {
		faktor = 1
	}
	bw, bh := max(256, int(float64(w)*faktor)/64*64), max(256, int(float64(h)*faktor)/64*64)
	pfad, _ := filepath.Abs(basis + ".png")

	arten := []string{"cpu"}
	if sdArtGeht == "vulkan" || (sdArtGeht == "" && hardware().Grafik && sdExe("vulkan") != "") {
		arten = []string{"vulkan", "cpu"}
	}
	if sdArtGeht == "cpu" {
		arten = []string{"cpu"}
	}
	var letzter error
	for _, art := range arten {
		exe := sdExe(art)
		if exe == "" {
			continue
		}
		cmd := exec.Command(exe, "-m", sdModell(), "-p", prompt, "-n", negativPrompt,
			"-W", fmt.Sprint(bw), "-H", fmt.Sprint(bh), "--steps", "4", "--cfg-scale", "1.0",
			"--sampling-method", "euler_a", "-s", fmt.Sprint(seed), "-o", pfad)
		cmd.Dir = filepath.Dir(exe)
		versteckeFenster(cmd)
		start := time.Now()
		out, err := cmd.CombinedOutput()
		if err == nil && existiert(pfad) {
			if sdArtGeht == "" {
				sdArtGeht = art
				if log != nil {
					log(fmt.Sprintf("Bild-KI läuft mit %s (%.0f Sekunden pro Bild)", map[string]string{"vulkan": "Grafikkarte", "cpu": "Prozessor"}[art], time.Since(start).Seconds()))
				}
			}
			return pfad, nil
		}
		letzter = fmt.Errorf("%s: %v %s", art, err, kurz(letzte(string(out), 300), 300))
	}
	if letzter == nil {
		letzter = errors.New("Bild-KI ist noch nicht eingerichtet")
	}
	return "", letzter
}

// ---------------- Übersicht ----------------

type Komponente struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Beschreibung string `json:"beschreibung"`
	Groesse      string `json:"groesse"`
	Bereit       bool   `json:"bereit"`
	Noetig       bool   `json:"noetig"`
}

func komponenten() []Komponente {
	modell, _ := waehleModell()
	gr := map[string]string{"qwen3:8b": "ca. 6 GB", "qwen3:4b": "ca. 3.5 GB", "qwen3:1.7b": "ca. 2.5 GB"}[modell]
	return []Komponente{
		{"gehirn", "🧠 Gehirn", "Chatten, Code, Texte, Video-Scripts – " + modell, gr, gehirnBereit(), true},
		{"stimme", "🎙️ Stimme", "Spricht deine Videos – " + aktuelleStimme().Name, "ca. 140 MB", stimmeBereit(), true},
		{"schnitt", "🎬 Videoschnitt", "Schneidet Videos zusammen (ffmpeg)", "ca. 100 MB", ffmpegBereit(nil) == nil, true},
		{"bilder", "🎨 Bilder", "Malt Bilder für Videos und den Bild-Modus (SD-Turbo)", "ca. 2.2 GB", bilderBereit(), false},
	}
}

func einrichten(was string, log Logger) (any, error) {
	schritte := []struct {
		id string
		f  func(Logger) error
	}{
		{"schnitt", func(l Logger) error { return ffmpegBereit(l) }},
		{"stimme", stimmeEinrichten},
		{"gehirn", gehirnEinrichten},
		{"bilder", bilderEinrichten},
	}
	var fertig, fehler []string
	for _, s := range schritte {
		if was != "alle" && was != s.id {
			continue
		}
		name := s.id
		for _, k := range komponenten() {
			if k.ID == s.id {
				name = k.Name
				if k.Bereit && was == "alle" {
					fertig = append(fertig, name+" war schon bereit")
					name = ""
				}
			}
		}
		if name == "" {
			continue
		}
		log("── " + name + " einrichten ──")
		if err := s.f(log); err != nil {
			fehlerLoggen("Einrichtung " + s.id + ": " + err.Error())
			log("! " + name + ": " + err.Error())
			fehler = append(fehler, name+": "+err.Error())
			continue
		}
		fertig = append(fertig, name+" ist bereit ✓")
	}
	sort.Strings(fertig)
	text := "**Einrichtung fertig!**\n\n"
	for _, f := range fertig {
		text += "- " + f + "\n"
	}
	if len(fehler) > 0 {
		text += "\n**Das ging noch nicht:**\n"
		for _, f := range fehler {
			text += "- " + f + "\n"
		}
		text += "\nKlick auf „Nochmal“, um es erneut zu versuchen."
	} else {
		text += "\nAlles läuft jetzt auf deinem PC – ohne fremde KI-Dienste, ohne Keys, ohne Limit."
	}
	return map[string]any{"text": text}, nil
}

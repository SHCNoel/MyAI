package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// herunterladen lädt eine Datei mit Fortschrittsanzeige.
func herunterladen(quelle, ziel string, log Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", quelle, nil)
	req.Header.Set("User-Agent", "KI-Studio/"+VERSION)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Download HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(ziel + ".part")
	if err != nil {
		return err
	}
	gesamt, fertig, letzte := resp.ContentLength, int64(0), -1
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			fertig += int64(n)
			if gesamt > 0 {
				if p := int(fertig * 100 / gesamt); p/10 != letzte {
					letzte = p / 10
					log(fmt.Sprintf("Download: %d%% (%d / %d MB)", p, fertig>>20, gesamt>>20))
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	f.Close()
	return os.Rename(ziel+".part", ziel)
}

func ollamaExe() string {
	for _, p := range []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Ollama", "ollama.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Ollama", "ollama.exe"),
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("ollama"); err == nil {
		return p
	}
	return ""
}

func waehleModell() (string, string) {
	gb := arbeitsspeicherGB()
	switch {
	case gb >= 15:
		return "qwen3:8b", fmt.Sprintf("%.0f GB Arbeitsspeicher → grosses Modell (qwen3:8b, ca. 5 GB)", gb)
	case gb >= 7:
		return "qwen3:4b", fmt.Sprintf("%.0f GB Arbeitsspeicher → mittleres Modell (qwen3:4b, ca. 2.5 GB)", gb)
	default:
		return "qwen3:1.7b", fmt.Sprintf("%.0f GB Arbeitsspeicher → kleines Modell (qwen3:1.7b, ca. 1.4 GB)", gb)
	}
}

// ollamaEinrichten installiert Ollama (falls nötig), startet es und lädt ein passendes Modell.
func ollamaEinrichten(log Logger) (any, error) {
	if !ollamaLaeuft() {
		exe := ollamaExe()
		if exe == "" {
			if runtime.GOOS != "windows" {
				return nil, errors.New("bitte Ollama von ollama.com installieren")
			}
			log("Lade Ollama herunter (ca. 1 GB, einmalig) ...")
			setup := filepath.Join(os.TempDir(), "OllamaSetup.exe")
			if err := herunterladen("https://ollama.com/download/OllamaSetup.exe", setup, log); err != nil {
				return nil, fmt.Errorf("Ollama-Download: %w", err)
			}
			log("Installiere Ollama ...")
			cmd := exec.Command(setup, "/VERYSILENT", "/NORESTART", "/SUPPRESSMSGBOXES")
			if err := cmd.Run(); err != nil {
				return nil, fmt.Errorf("Ollama-Installation: %w", err)
			}
			_ = os.Remove(setup)
			exe = ollamaExe()
			if exe == "" {
				return nil, errors.New("Ollama wurde installiert, aber nicht gefunden – bitte den PC neu starten")
			}
		}
		log("Starte Ollama ...")
		for i := 0; i < 10 && !ollamaLaeuft(); i++ {
			time.Sleep(time.Second)
		}
		if !ollamaLaeuft() {
			cmd := exec.Command(exe, "serve")
			versteckeFenster(cmd)
			_ = cmd.Start()
			for i := 0; i < 40 && !ollamaLaeuft(); i++ {
				time.Sleep(time.Second)
			}
		}
		if !ollamaLaeuft() {
			return nil, errors.New("Ollama startet nicht – bitte den PC neu starten und nochmal versuchen")
		}
	}

	modell, grund := waehleModell()
	log(grund)
	log("Lade das KI-Modell herunter (einmalig, kann ein paar Minuten dauern) ...")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	body := strings.NewReader(fmt.Sprintf(`{"model":%q,"stream":true}`, modell))
	req, _ := http.NewRequestWithContext(ctx, "POST", cfg.OllamaURL+"/api/pull", body)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	letzte := -1
	for sc.Scan() {
		var z struct {
			Status    string `json:"status"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &z) != nil {
			continue
		}
		if z.Error != "" {
			return nil, errors.New("Ollama: " + z.Error)
		}
		if z.Total > 0 {
			if p := int(z.Completed * 100 / z.Total); p/10 != letzte {
				letzte = p / 10
				log(fmt.Sprintf("Modell: %d%% (%d / %d MB)", p, z.Completed>>20, z.Total>>20))
			}
		}
	}

	cfg.OllamaModell = modell
	speichereConfig()
	log("Teste das neue Gehirn ...")
	antwort, err := anbieterOllama([]Msg{{"user", "Sag in einem kurzen Satz auf Deutsch Hallo."}}, chatSystem, 80)
	if err != nil {
		return nil, fmt.Errorf("Modell geladen, aber Test fehlgeschlagen: %w", err)
	}
	return map[string]any{"text": "**Fertig!** Dein Gratis-Gehirn (" + modell + ") läuft jetzt auf deinem PC – ohne Internet-Dienst und ohne Limit.\n\nTest-Antwort: „" + strings.TrimSpace(antwort) + "“\n\nAb jetzt benutzt die App automatisch dieses Gehirn."}, nil
}

func speichereConfig() {
	d, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(filepath.Join(appDir, "config.json"), d, 0o644)
}

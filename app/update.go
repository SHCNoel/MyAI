package main

// Auto-Update über GitHub-Releases (Repo SHCNoel/MyAI) + Selbst-Installation in den App-Ordner.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const updateRepo = "SHCNoel/MyAI"

var fensterProzess *os.Process

type UpdateInfo struct {
	Verfuegbar bool   `json:"verfuegbar"`
	Version    string `json:"version"`
	Aktuell    string `json:"aktuell"`
	Notizen    string `json:"notizen"`
	Fehler     string `json:"fehler,omitempty"`
	assetAPI   string
	assetURL   string
}

var (
	updateMu    sync.Mutex
	letztesInfo *UpdateInfo
)

func githubToken() string {
	if d, err := os.ReadFile(filepath.Join(appDir, "github_token.txt")); err == nil {
		return strings.TrimSpace(string(d))
	}
	return ""
}

func versionZahl(v string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "v"), "V"))
	return n
}

func updatePruefen() UpdateInfo {
	info := UpdateInfo{Aktuell: VERSION}
	h := map[string]string{"Accept": "application/vnd.github+json"}
	if t := githubToken(); t != "" {
		h["Authorization"] = "Bearer " + t
	}
	a, err := httpAnfrage("GET", umgebung("KISTUDIO_UPDATE_URL", "https://api.github.com")+"/repos/"+updateRepo+"/releases/latest", h, nil, 20*time.Second)
	if err != nil {
		info.Fehler = kurzerFehler(err)
		return info
	}
	if a.Status == 404 {
		info.Fehler = "Kein Update gefunden (Repo privat oder noch keine Version veröffentlicht)"
		return info
	}
	if a.Status != 200 {
		info.Fehler = fmt.Sprintf("GitHub HTTP %d", a.Status)
		return info
	}
	var r struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
			DL   string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(a.Daten, &r); err != nil {
		info.Fehler = err.Error()
		return info
	}
	info.Version, info.Notizen = r.Tag, kurz(r.Body, 2000)
	for _, as := range r.Assets {
		if strings.EqualFold(as.Name, "KI-Studio.exe") {
			info.assetAPI, info.assetURL = as.URL, as.DL
		}
	}
	info.Verfuegbar = versionZahl(r.Tag) > versionZahl(VERSION) && info.assetAPI != ""
	updateMu.Lock()
	letztesInfo = &info
	updateMu.Unlock()
	return info
}

// updateInstallieren lädt die neue .exe, tauscht sie aus und startet die App neu.
func updateInstallieren(log Logger) error {
	if runtime.GOOS != "windows" {
		return errors.New("Updates gibt es nur unter Windows")
	}
	info := updatePruefen()
	if !info.Verfuegbar {
		if info.Fehler != "" {
			return errors.New(info.Fehler)
		}
		return errors.New("du hast schon die neueste Version")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	neu := exe + ".neu"
	req, _ := http.NewRequest("GET", info.assetAPI, nil)
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "KI-Studio/"+VERSION)
	if t := githubToken(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Download HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(neu)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil || n < 1<<20 {
		os.Remove(neu)
		return errors.New("Download unvollständig")
	}
	kopf := make([]byte, 2)
	if g, err := os.Open(neu); err == nil {
		_, _ = g.Read(kopf)
		g.Close()
	}
	if string(kopf) != "MZ" {
		os.Remove(neu)
		return errors.New("Download ist keine gültige App")
	}
	alt := fmt.Sprintf("%s.alt-%d", exe, time.Now().Unix())
	if err := os.Rename(exe, alt); err != nil {
		return err
	}
	if err := os.Rename(neu, exe); err != nil {
		_ = os.Rename(alt, exe)
		return err
	}
	if log != nil {
		log("Update installiert – starte neu ...")
	}
	go func() {
		time.Sleep(800 * time.Millisecond)
		// Altes Fenster und alles Alte sauber schliessen, bevor die neue Version startet
		if fensterProzess != nil {
			_ = fensterProzess.Kill()
		}
		ollamaStoppen()
		_ = os.Remove(filepath.Join(appDir, ".laeuft"))
		time.Sleep(500 * time.Millisecond)
		cmd := exec.Command(exe)
		cmd.Dir = filepath.Dir(exe)
		_ = cmd.Start()
		os.Exit(0)
	}()
	return nil
}

// altesAufraeumen löscht alte Versionen nach einem Update.
func altesAufraeumen() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	eintraege, _ := os.ReadDir(filepath.Dir(exe))
	for _, e := range eintraege {
		if strings.Contains(e.Name(), ".exe.alt-") || strings.HasSuffix(e.Name(), ".exe.neu") {
			_ = os.Remove(filepath.Join(filepath.Dir(exe), e.Name()))
		}
	}
}

// laufendeAdresse liest, ob in diesem App-Ordner schon eine Instanz läuft.
func laufendeAdresse(dir string) string {
	d, err := os.ReadFile(filepath.Join(dir, ".laeuft"))
	if err != nil {
		return ""
	}
	adr := strings.TrimSpace(string(d))
	if a, err := httpAnfrage("GET", adr+"api/ping", nil, nil, 2*time.Second); err == nil && a.Status == 200 {
		return adr
	}
	return ""
}

func laufendeBeenden(dir string) {
	adr := laufendeAdresse(dir)
	if adr == "" {
		return
	}
	_, _ = httpAnfrage("POST", adr+"api/beenden", nil, map[string]bool{"ok": true}, 3*time.Second)
	for i := 0; i < 20 && laufendeAdresse(dir) != ""; i++ {
		time.Sleep(300 * time.Millisecond)
	}
	time.Sleep(1200 * time.Millisecond)
}

func fehlerLoggenIn(dir, s string) {
	f, err := os.OpenFile(filepath.Join(dir, "fehler.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(f, "%s  %s\n", time.Now().Format(time.RFC3339), s)
		f.Close()
	}
}

func installOrdnerOderApp() string {
	if os.Getenv("LOCALAPPDATA") != "" {
		return installOrdner()
	}
	return appDir
}

func installOrdner() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "KI-Studio")
}

// selbstInstallieren kopiert die App beim ersten Start in ihren festen Ordner (für Updates und das Desktop-Symbol)
// und nimmt die Daten der alten Version mit. Gibt true zurück, wenn die installierte Version gestartet wurde.
func selbstInstallieren() bool {
	if runtime.GOOS != "windows" || os.Getenv("KISTUDIO_DIR") != "" || os.Getenv("LOCALAPPDATA") == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	ziel := installOrdner()
	zielExe := filepath.Join(ziel, "KI-Studio.exe")
	if strings.EqualFold(filepath.Clean(exe), filepath.Clean(zielExe)) {
		return false
	}
	_ = os.MkdirAll(ziel, 0o755)
	// Nicht ältere Version über neuere kopieren
	if existiert(zielExe) {
		if b, err := os.ReadFile(filepath.Join(ziel, ".version")); err == nil && versionZahl(string(b)) > versionZahl(VERSION) {
			_ = exec.Command(zielExe).Start()
			return true
		}
	}
	laufendeBeenden(ziel) // alte Version schliessen, damit sie ersetzt werden kann
	if err := kopiere(exe, zielExe+".tmp"); err != nil {
		return false
	}
	_ = os.Remove(zielExe)
	if err := os.Rename(zielExe+".tmp", zielExe); err != nil {
		// Datei noch gesperrt: laufende .exe umbenennen (erlaubt Windows) und neue an ihren Platz
		_ = os.Rename(zielExe, fmt.Sprintf("%s.alt-%d", zielExe, time.Now().Unix()))
		if err := os.Rename(zielExe+".tmp", zielExe); err != nil {
			fehlerLoggenIn(ziel, "Installation fehlgeschlagen: "+err.Error())
			return false
		}
	}
	_ = os.WriteFile(filepath.Join(ziel, ".version"), []byte(VERSION), 0o644)
	// Daten der alten Version mitnehmen
	altDir := filepath.Dir(exe)
	for _, n := range []string{"ausgabe", "verlauf", "gedaechtnis", "musik", "tools", "config.json"} {
		von, nach := filepath.Join(altDir, n), filepath.Join(ziel, n)
		if existiert(von) && !existiert(nach) {
			_ = os.Rename(von, nach)
		}
	}
	_ = os.Remove(filepath.Join(ziel, ".eingerichtet")) // Desktop-Symbol neu auf den neuen Ort zeigen lassen
	cmd := exec.Command(zielExe)
	cmd.Dir = ziel
	return cmd.Start() == nil
}

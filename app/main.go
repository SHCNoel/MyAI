// KI-Studio – deine eigene KI-App: Chat, Videos, Bilder, Code und Texte.
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

const VERSION = "v10"

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "--selbsttest" {
		os.Exit(selbsttest(os.Args[2]))
	}
	if len(os.Args) >= 3 && os.Args[1] == "--fenster" {
		ladeConfig()
		os.Exit(fensterStarten(os.Args[2]))
	}
	if selbstInstallieren() {
		return
	}
	if p := os.Getenv("KISTUDIO_ICO_EXPORT"); p != "" {
		_ = os.WriteFile(p, iconICO(), 0o644)
		return
	}
	ladeConfig()
	gedaechtnisLaden()
	altesAufraeumen()
	defer ollamaStoppen()
	go func() {
		time.Sleep(8 * time.Second)
		updatePruefen()
	}()
	defer func() {
		if r := recover(); r != nil {
			fehlerLoggen(fmt.Sprintf("Absturz: %v\n%s", r, debug.Stack()))
		}
	}()

	// Läuft die App schon? Dann nur ein weiteres Fenster dazu öffnen.
	if adr := laufendeAdresse(appDir); adr != "" && os.Getenv("KISTUDIO_NUR_SERVER") == "" {
		appFensterOeffnen(adr)
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fehlerLoggen("Server-Start: " + err.Error())
		zeigeFehler("KI-Studio konnte nicht starten:\n" + err.Error())
		return
	}
	adresse := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
	srv := &http.Server{Handler: router(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()

	// Beim allerersten Start: Desktop- und Startmenü-Symbol anlegen
	// (und neu anlegen, wenn eine neue Version der .exe benutzt wird)
	marker := filepath.Join(appDir, ".eingerichtet")
	exe, _ := os.Executable()
	if alt, err := os.ReadFile(marker); err != nil || string(alt) != exe {
		if verknuepfungenErstellen() == nil {
			_ = os.WriteFile(marker, []byte(exe), 0o644)
		}
	}

	if os.Getenv("KISTUDIO_NUR_SERVER") != "" {
		fmt.Println(adresse)
		select {}
	}
	_ = os.WriteFile(filepath.Join(appDir, ".laeuft"), []byte(adresse), 0o644)
	defer os.Remove(filepath.Join(appDir, ".laeuft"))
	if exe, err := os.Executable(); err == nil && strings.EqualFold(filepath.Dir(exe), installOrdner()) {
		_ = os.WriteFile(filepath.Join(appDir, ".version"), []byte(VERSION), 0o644)
	}
	appFensterOeffnen(adresse)
	// Fenster zu, aber z.B. die Einrichtung lädt noch? Dann im Hintergrund fertig machen.
	for {
		jobsMu.Lock()
		aktiv := aktiveJobs
		jobsMu.Unlock()
		if aktiv == 0 {
			break
		}
		time.Sleep(2 * time.Second)
	}
}

// wartenBisGeschlossen beendet das Programm, sobald das App-Fenster zu ist
// (Abschiedssignal vom Fenster oder lange kein Lebenszeichen mehr).
func wartenBisGeschlossen() {
	for {
		time.Sleep(time.Second)
		pingMu.Lock()
		still := time.Since(letzterPing)
		tschuess := tschuessUm
		pingMu.Unlock()
		jobsMu.Lock()
		beschaeftigt := aktiveJobs > 0
		jobsMu.Unlock()
		if !tschuess.IsZero() && time.Since(tschuess) > 4*time.Second {
			return
		}
		if !beschaeftigt && still > 4*time.Minute {
			return
		}
	}
}

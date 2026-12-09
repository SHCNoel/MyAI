package main

// Speicherorte: Nutzer wählt selbst, wo fertige Dateien landen und wo die KI (Modelle) liegt.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Speicherort struct {
	Pfad     string  `json:"pfad"`
	FreiGB   float64 `json:"frei_gb"`
	GroesseG float64 `json:"groesse_gb"`
	Standard bool    `json:"standard"`
}

func ordnerGroesse(d string) int64 {
	var n int64
	_ = filepath.WalkDir(d, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if i, err := e.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

func speicherorte() map[string]Speicherort {
	return map[string]Speicherort{
		"ausgabe": {ausgabeDir(), freierPlatzGB(ausgabeDir()), 0, cfg.AusgabeOrdner == ""},
		"ki":      {toolsDir(), freierPlatzGB(toolsDir()), float64(ordnerGroesse(toolsDir())) / (1 << 30), cfg.KIOrdner == ""},
	}
}

// ordnerWaehlen zeigt den Windows-Dialog „Ordner auswählen“.
func ordnerWaehlen(titel, start string) (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("Ordnerwahl gibt es nur unter Windows")
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	skript := `Add-Type -AssemblyName System.Windows.Forms
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = ` + q(titel) + `
$d.ShowNewFolderButton = $true
$d.SelectedPath = ` + q(start) + `
$o = New-Object System.Windows.Forms.Form -Property @{TopMost = $true; ShowInTaskbar = $false}
if ($d.ShowDialog($o) -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $d.SelectedPath }`
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", skript)
	keinKonsolenFenster(cmd) // nur die Konsole verstecken – der Dialog selbst muss sichtbar sein!
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("Ordner-Dialog: %v", err)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "\ufeff")), nil
}

type Laufwerk struct {
	Pfad   string  `json:"pfad"`
	Name   string  `json:"name"`
	FreiGB float64 `json:"frei_gb"`
}

// unterordner listet Ordner für die eingebaute Ordnerwahl.
func unterordner(p string) ([]string, error) {
	e, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	var r []string
	for _, x := range e {
		n := x.Name()
		if x.IsDir() && !strings.HasPrefix(n, ".") && !strings.HasPrefix(n, "$") &&
			!strings.EqualFold(n, "System Volume Information") && !strings.EqualFold(n, "Windows") && !strings.EqualFold(n, "Recovery") {
			r = append(r, n)
		}
	}
	return r, nil
}

// ordnerPruefen stellt sicher, dass man dort schreiben kann.
func ordnerPruefen(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("bitte einen vollständigen Ordner wählen (z.B. D:\\MyAI)")
	}
	p = filepath.Clean(p)
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", fmt.Errorf("Ordner kann nicht erstellt werden: %v", err)
	}
	test := filepath.Join(p, ".schreibtest")
	if err := os.WriteFile(test, []byte("ok"), 0o644); err != nil {
		return "", errors.New("in diesem Ordner darf die App nicht schreiben – bitte einen anderen wählen")
	}
	_ = os.Remove(test)
	return p, nil
}

// verschiebeInhalt zieht alles von „von“ nach „nach“ um (schnell per Umbenennen, sonst kopieren + löschen).
func verschiebeInhalt(von, nach string, log Logger) error {
	if strings.EqualFold(filepath.Clean(von), filepath.Clean(nach)) || !existiert(von) {
		return nil
	}
	if innerhalb(von, nach) {
		return errors.New("der neue Ordner darf nicht im alten liegen")
	}
	eintraege, err := os.ReadDir(von)
	if err != nil {
		return err
	}
	gesamt := ordnerGroesse(von)
	var fertig int64
	letzte := -1
	melde := func(n int64) {
		fertig += n
		if log != nil && gesamt > 0 {
			if p := int(fertig * 100 / gesamt); p/5 != letzte {
				letzte = p / 5
				log(fmt.Sprintf("Verschiebe ... %d%% (%.1f / %.1f GB)", p, float64(fertig)/(1<<30), float64(gesamt)/(1<<30)))
			}
		}
	}
	for _, e := range eintraege {
		q, z := filepath.Join(von, e.Name()), filepath.Join(nach, e.Name())
		if !existiert(z) && os.Rename(q, z) == nil { // gleiche Festplatte: sofort fertig
			melde(ordnerGroesse(z))
			continue
		}
		err := filepath.WalkDir(q, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(q, p)
			ziel := filepath.Join(z, rel)
			if d.IsDir() {
				return os.MkdirAll(ziel, 0o755)
			}
			n, err := dateiKopieren(p, ziel)
			melde(n)
			return err
		})
		if err != nil {
			return fmt.Errorf("Kopieren fehlgeschlagen (%v) – die Dateien am alten Ort sind noch da", err)
		}
		_ = os.RemoveAll(q)
	}
	return nil
}

func dateiKopieren(von, nach string) (int64, error) {
	_ = os.MkdirAll(filepath.Dir(nach), 0o755)
	q, err := os.Open(von)
	if err != nil {
		return 0, err
	}
	defer q.Close()
	z, err := os.Create(nach + ".kopie")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(z, q)
	z.Close()
	if err != nil {
		os.Remove(nach + ".kopie")
		return n, err
	}
	_ = os.Remove(nach)
	return n, os.Rename(nach+".kopie", nach)
}

// speicherortAendern stellt einen neuen Ort ein und zieht auf Wunsch alles dorthin um.
func speicherortAendern(art, ziel string, verschieben bool, log Logger) (any, error) {
	if log == nil {
		log = func(string) {}
	}
	if ziel == "standard" {
		ziel = map[string]string{"ki": filepath.Join(appDir, "tools"), "ausgabe": filepath.Join(appDir, "ausgabe")}[art]
	}
	p, err := ordnerPruefen(ziel)
	if err != nil {
		return nil, err
	}
	alt := map[string]string{"ki": toolsDir(), "ausgabe": ausgabeDir()}[art]
	if alt == "" {
		return nil, errors.New("unbekannter Speicherort")
	}
	name := map[string]string{"ki": "Die KI", "ausgabe": "Deine Dateien"}[art]
	if verschieben && !strings.EqualFold(filepath.Clean(alt), p) {
		groesse := float64(ordnerGroesse(alt)) / (1 << 30)
		if frei := freierPlatzGB(p); frei > 0 && frei < groesse+0.5 {
			return nil, fmt.Errorf("auf dem Ziel ist zu wenig Platz frei (%.1f GB frei, %.1f GB nötig)", frei, groesse)
		}
		if art == "ki" {
			log("Stoppe das Gehirn kurz ...")
			ollamaStoppen()
			ollamaMu.Lock()
			ollamaAdr = ""
			ollamaMu.Unlock()
			time.Sleep(1500 * time.Millisecond)
		}
		log(fmt.Sprintf("Verschiebe %.1f GB nach %s ...", groesse, p))
		if err := verschiebeInhalt(alt, p, log); err != nil {
			return nil, err
		}
	}
	standard := strings.EqualFold(p, filepath.Clean(filepath.Join(appDir, map[string]string{"ki": "tools", "ausgabe": "ausgabe"}[art])))
	wert := p
	if standard {
		wert = ""
	}
	if art == "ki" {
		cfg.KIOrdner = wert
	} else {
		cfg.AusgabeOrdner = wert
	}
	speichereConfig()
	log("Fertig ✓")
	return map[string]any{"text": fmt.Sprintf("**Erledigt!** %s %s jetzt hier:\n\n`%s`", name, map[bool]string{true: "liegt", false: "liegen"}[art == "ki"], p)}, nil
}

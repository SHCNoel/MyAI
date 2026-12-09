package main

// Selbsttest: richtet alles ein und probiert jede Funktion aus (für den automatischen Test auf Windows).

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func selbsttest(ausgabe string) int {
	_ = os.MkdirAll(ausgabe, 0o755)
	ergebnis := map[string]string{}
	fehler := 0
	log := func(s string) { fmt.Println(time.Now().Format("15:04:05"), s) }
	pruefe := func(name string, f func() (string, error)) {
		start := time.Now()
		log("=== " + name + " ===")
		info, err := f()
		if err != nil {
			fehler++
			ergebnis[name] = "FEHLER: " + err.Error()
		} else {
			ergebnis[name] = fmt.Sprintf("OK (%.0fs) %s", time.Since(start).Seconds(), info)
		}
		log(name + ": " + ergebnis[name])
	}
	ladeConfig()
	gedaechtnisLaden()
	log(fmt.Sprintf("Hardware: %+v", hardware()))

	pruefe("einrichtung", func() (string, error) {
		r, _ := einrichten("alle", log)
		b, _ := json.Marshal(r)
		for _, k := range komponenten() {
			if !k.Bereit {
				return string(b), fmt.Errorf("%s nicht bereit", k.ID)
			}
		}
		return "", nil
	})
	pruefe("chat", func() (string, error) {
		var teile int
		r, err := denke("chat", []Msg{{"user", "Erkläre in zwei Sätzen, was ein Vulkan ist."}}, "aus", nil, log, func(string) { teile++ })
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d Live-Teile: %s", teile, kurz(fmt.Sprint(r["text"]), 200)), nil
	})
	pruefe("recherche+bilder", func() (string, error) {
		r, err := denke("chat", []Msg{{"user", "Wie sieht ein Axolotl aus und wo lebt er?"}}, "an", nil, log, nil)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"quellen": r["quellen"], "bilder": r["bilder"]})
		return kurz(string(b), 400), nil
	})
	pruefe("code", func() (string, error) {
		r, err := denke("code", []Msg{{"user", "Roblox Luau: Ein Script, das jedem Spieler beim Beitreten 100 Coins in leaderstats gibt."}}, "aus", nil, log, nil)
		if err != nil {
			return "", err
		}
		return kurz(fmt.Sprint(r["text"]), 300), nil
	})
	pruefe("bild", func() (string, error) {
		ordner, pfade, prompt, err := macheBilder("Ein roter Fuchs im Schnee", 1, false, true, log)
		if err != nil {
			return "", err
		}
		for i, p := range pfade {
			_ = kopiere(p, filepath.Join(ausgabe, fmt.Sprintf("bild_%d%s", i+1, filepath.Ext(p))))
		}
		return ordner + " | " + prompt, nil
	})
	pruefe("stimme", func() (string, error) {
		p, n, w, err := sprichMit("Hallo! Ich bin deine eigene KI und laufe komplett auf deinem PC.", filepath.Join(ausgabe, "stimme"), nil)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s, %d Wörter, %s", n, len(w), p), nil
	})
	pruefe("video", func() (string, error) {
		v, err := macheVideo("Drei verrückte Fakten über Oktopusse", 20, "spannend", true, "Deutsch", "an", log)
		if err != nil {
			return "", err
		}
		_ = kopiere(v.Pfad, filepath.Join(ausgabe, "video.mp4"))
		d, _ := dauer(v.Pfad)
		return fmt.Sprintf("%.1fs – %s", d, v.Titel), nil
	})
	pruefe("fenster", func() (string, error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		adr := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
		go func() { _ = http.Serve(ln, router()) }()
		pingMu.Lock()
		vorher := letzterPing
		pingMu.Unlock()
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "--fenster", adr)
		cmd.Env = append(os.Environ(), "KISTUDIO_DIR="+appDir)
		if err := cmd.Start(); err != nil {
			return "", err
		}
		ende := make(chan error, 1)
		go func() { ende <- cmd.Wait() }()
		for i := 0; i < 120; i++ {
			select {
			case err := <-ende:
				return "", fmt.Errorf("Fenster-Prozess beendet: %v", err)
			case <-time.After(time.Second):
			}
			pingMu.Lock()
			neu := letzterPing.After(vorher)
			pingMu.Unlock()
			if neu {
				time.Sleep(6 * time.Second) // Zeit für einen Screenshot
				screenshot(filepath.Join(ausgabe, "fenster.png"))
				_ = cmd.Process.Kill()
				return "Oberfläche im echten Fenster geladen", nil
			}
		}
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("Oberfläche hat sich nach 120s nicht gemeldet")
	})

	pruefe("speicherorte", func() (string, error) {
		neuKI := filepath.Join(filepath.Dir(appDir), "neuer-ort", "MyAI-KI")
		neuAus := filepath.Join(filepath.Dir(appDir), "neuer-ort", "Dateien")
		vorher := ordnerGroesse(toolsDir())
		if _, err := speicherortAendern("ki", neuKI, true, log); err != nil {
			return "", err
		}
		if _, err := speicherortAendern("ausgabe", neuAus, true, log); err != nil {
			return "", err
		}
		if toolsDir() != neuKI || ausgabeDir() != neuAus {
			return "", fmt.Errorf("Ordner nicht übernommen: %s / %s", toolsDir(), ausgabeDir())
		}
		for _, k := range komponenten() {
			if !k.Bereit {
				return "", fmt.Errorf("%s nach dem Umzug nicht bereit", k.ID)
			}
		}
		a, err := frageText("Sag kurz Hallo.", "", 40)
		if err != nil {
			return "", fmt.Errorf("Gehirn am neuen Ort: %w", err)
		}
		return fmt.Sprintf("%.1f GB verschoben, Gehirn sagt: %s", float64(vorher)/(1<<30), kurz(a, 60)), nil
	})

	b, _ := json.MarshalIndent(ergebnis, "", "  ")
	_ = os.WriteFile(filepath.Join(ausgabe, "ergebnis.json"), b, 0o644)
	fmt.Println(string(b))
	ollamaStoppen()
	return fehler
}

func screenshot(pfad string) {
	skript := `Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bmp=New-Object System.Drawing.Bitmap $b.Width,$b.Height
$g=[System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($b.Location,[System.Drawing.Point]::Empty,$b.Size)
$bmp.Save('` + pfad + `')`
	_ = exec.Command("powershell", "-NoProfile", "-Command", skript).Run()
}

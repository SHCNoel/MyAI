package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const negativPrompt = "text, letters, watermark, logo, blurry, low quality, deformed, extra fingers, ugly"

func sdLaeuft() bool {
	a, err := httpAnfrage("GET", cfg.SDWebUIURL+"/sdapi/v1/sd-models", nil, nil, 2*time.Second)
	return err == nil && a.Status == 200
}

func bildSD(prompt, basis string, w, h, seed int) (string, error) {
	faktor := 1024.0 / float64(max(w, h))
	bw, bh := int(float64(w)*faktor)/64*64, int(float64(h)*faktor)/64*64
	a, err := httpAnfrage("POST", cfg.SDWebUIURL+"/sdapi/v1/txt2img", nil, map[string]any{
		"prompt": prompt, "negative_prompt": negativPrompt, "width": bw, "height": bh,
		"steps": 28, "cfg_scale": 6, "seed": seed,
	}, 15*time.Minute)
	if err != nil {
		return "", err
	}
	if a.Status != 200 {
		return "", fmt.Errorf("Stable Diffusion HTTP %d", a.Status)
	}
	var r struct{ Images []string }
	if err := json.Unmarshal(a.Daten, &r); err != nil || len(r.Images) == 0 {
		return "", errors.New("Stable Diffusion: kein Bild in der Antwort")
	}
	daten, err := base64.StdEncoding.DecodeString(r.Images[0])
	if err != nil {
		return "", err
	}
	pfad := basis + ".png"
	return pfad, os.WriteFile(pfad, daten, 0o644)
}

var (
	pollBildMu     sync.Mutex
	pollBildLetzte time.Time
)

func bildPollinations(prompt, basis string, w, h, seed int, log Logger) (string, error) {
	p := url.PathEscape(kurz(prompt, 1200))
	q := fmt.Sprintf("width=%d&height=%d&seed=%d&nologo=true&model=%s", w, h, seed, url.QueryEscape(cfg.PollinationsBildModell))
	adressen := []string{"https://image.pollinations.ai/prompt/" + p + "?" + q}
	if pollKey != "" {
		adressen = []string{"https://gen.pollinations.ai/image/" + p + "?" + q + "&key=" + url.QueryEscape(pollKey)}
	}
	letzter := "?"
	for v := 0; v < 5; v++ {
		u := adressen[v%len(adressen)]
		if pollKey == "" {
			// Gratis-Zugang ohne Key: höchstens ein Bild alle ~16 Sekunden
			pollBildMu.Lock()
			if warte := 16*time.Second - time.Since(pollBildLetzte); warte > 0 {
				if v == 0 && log != nil {
					log(fmt.Sprintf("Kurze Pause (%ds) – der Gratis-Bildserver erlaubt nur ein Bild alle paar Sekunden", int(warte.Seconds())+1))
				}
				time.Sleep(warte)
			}
			pollBildLetzte = time.Now()
			pollBildMu.Unlock()
		}
		a, err := httpAnfrage("GET", u, nil, nil, 4*time.Minute)
		switch {
		case err != nil:
			letzter = kurzerFehler(err)
		case a.Status == 429:
			letzter = "zu viele Anfragen"
			time.Sleep(20 * time.Second)
			continue
		case a.Status != 200:
			letzter = fmt.Sprintf("HTTP %d", a.Status)
			if a.Status == 401 || a.Status == 403 || a.Status == 404 {
				return "", fmt.Errorf("Pollinations-Bilder: %s (in den Einstellungen einen Gratis-Pollinations-Key eintragen)", letzter)
			}
		case strings.HasPrefix(a.Typ, "image"):
			ext := ".jpg"
			if _, format, derr := image.DecodeConfig(bytes.NewReader(a.Daten)); derr == nil {
				if format == "png" {
					ext = ".png"
				}
			} else if strings.Contains(a.Typ, "webp") {
				ext = ".webp"
			} else if strings.Contains(a.Typ, "png") {
				ext = ".png"
			}
			pfad := basis + ext
			return pfad, os.WriteFile(pfad, a.Daten, 0o644)
		default:
			letzter = "keine Bilddaten (" + a.Typ + ")"
		}
		time.Sleep(time.Duration(4+v*5) * time.Second)
	}
	return "", fmt.Errorf("Pollinations antwortet nicht (%s)", letzter)
}

func platzhalter(basis string, w, h, seed int) (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r0, g0, b0 := float64(seed*53%120+20), float64(seed*97%120+20), float64(seed*31%120+60)
	for y := 0; y < h; y++ {
		t := float64(y) / float64(h)
		c := color.RGBA{uint8(r0*(1-t) + 10*t), uint8(g0*(1-t) + 10*t), uint8(b0*(1-t) + 10*t), 255}
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	pfad := basis + ".png"
	f, err := os.Create(pfad)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return pfad, png.Encode(f, img)
}

// erstelleBild malt ein Bild – lokal (stable-diffusion.cpp oder eigenes SD-WebUI) – und gibt Pfad und Quelle zurück.
func erstelleBild(prompt, basis string, w, h, seed int, log Logger) (string, string) {
	if log == nil {
		log = func(string) {}
	}
	if u := os.Getenv("KISTUDIO_SD_URL"); u != "" { // für Tests
		cfg.SDWebUIURL = u
		if p, err := bildSD(prompt, basis, w, h, seed); err == nil {
			return p, "lokal"
		}
	}
	if cfg.BildAnbieter == "sdwebui" || (cfg.BildAnbieter != "lokal" && sdLaeuft()) {
		if p, err := bildSD(prompt, basis, w, h, seed); err == nil {
			return p, "sdwebui"
		} else {
			log("! Eigenes SD-WebUI ging nicht: " + kurzerFehler(err))
		}
	}
	if bilderBereit() {
		p, err := bildLokal(prompt, basis, w, h, seed, log)
		if err == nil {
			return p, "lokal"
		}
		log("! Bild-KI: " + kurz(err.Error(), 300))
	} else {
		log("! Die Bild-KI ist noch nicht eingerichtet (Einrichtung → Bilder)")
	}
	pfad, _ := platzhalter(basis, w, h, seed)
	return pfad, "platzhalter"
}

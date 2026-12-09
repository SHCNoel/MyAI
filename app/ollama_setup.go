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
	"path/filepath"
	"strings"
	"time"
)

// herunterladen lädt eine Datei mit Fortschrittsanzeige.
func herunterladen(quelle, ziel string, log Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", quelle, nil)
	req.Header.Set("User-Agent", "KI-Studio/"+VERSION)
	// Abgebrochenen Download fortsetzen statt neu anzufangen
	var schon int64
	if st, err := os.Stat(ziel + ".part"); err == nil && st.Size() > 0 {
		schon = st.Size()
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", schon))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 416 && schon > 0 { // war schon fertig
		return os.Rename(ziel+".part", ziel)
	}
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return fmt.Errorf("Download HTTP %d", resp.StatusCode)
	}
	var f *os.File
	if resp.StatusCode == 206 {
		f, err = os.OpenFile(ziel+".part", os.O_APPEND|os.O_WRONLY, 0o644)
		if log != nil {
			log(fmt.Sprintf("Setze Download fort (%d MB waren schon da) ...", schon>>20))
		}
	} else {
		schon = 0
		f, err = os.Create(ziel + ".part")
	}
	if err != nil {
		return err
	}
	gesamt, fertig, letzte := resp.ContentLength+schon, schon, -1
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			fertig += int64(n)
			if gesamt > 0 && log != nil {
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

// ollamaPull lädt ein Modell ins lokale Gehirn (mit Fortschritt).
func ollamaPull(modell string, log Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", ollamaURL()+"/api/pull", strings.NewReader(fmt.Sprintf(`{"model":%q,"stream":true}`, modell)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	letzte := -1
	erfolg := false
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
			return errors.New("Modell-Download: " + z.Error)
		}
		if z.Status == "success" {
			erfolg = true
		}
		if z.Total > 0 && log != nil {
			if p := int(z.Completed * 100 / z.Total); p/10 != letzte {
				letzte = p / 10
				log(fmt.Sprintf("Modell: %d%% (%d / %d MB)", p, z.Completed>>20, z.Total>>20))
			}
		}
	}
	if !erfolg {
		return errors.New("Modell-Download wurde unterbrochen")
	}
	return nil
}

func speichereConfig() {
	d, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(filepath.Join(appDir, "config.json"), d, 0o644)
}

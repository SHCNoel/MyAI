package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var ffmpegExe string

// ---------------- ffmpeg finden / herunterladen ----------------

func ffmpegBereit(log Logger) error {
	if ffmpegExe != "" {
		return nil
	}
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name = "ffmpeg.exe"
	}
	lokal := filepath.Join(appDir, "tools", name)
	if _, err := os.Stat(lokal); err == nil {
		ffmpegExe = lokal
		return nil
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		ffmpegExe = p
		return nil
	}
	if runtime.GOOS != "windows" {
		return errors.New("ffmpeg nicht gefunden – bitte installieren")
	}
	if log == nil {
		return errors.New("Videoschnitt ist noch nicht eingerichtet")
	}
	log("Einmaliger Download des Schnittprogramms (ffmpeg, ca. 100 MB) ...")
	quellen := []string{
		"https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip",
		"https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip",
	}
	var fehler []string
	for _, q := range quellen {
		if err := ladeFFmpeg(q, lokal, log); err != nil {
			fehler = append(fehler, err.Error())
			log("! Quelle ging nicht: " + err.Error())
			continue
		}
		ffmpegExe = lokal
		log("Schnittprogramm ist bereit.")
		return nil
	}
	return errors.New("ffmpeg konnte nicht geladen werden: " + strings.Join(fehler, " | "))
}

func ladeFFmpeg(quelle, ziel string, log Logger) error {
	_ = os.MkdirAll(filepath.Dir(ziel), 0o755)
	zipPfad := filepath.Join(filepath.Dir(ziel), "ffmpeg-download.zip")
	defer os.Remove(zipPfad)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", quelle, nil)
	req.Header.Set("User-Agent", "KI-Studio/"+VERSION)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(zipPfad)
	if err != nil {
		return err
	}
	gesamt := resp.ContentLength
	var fertig int64
	letzteAnzeige := -1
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
				p := int(fertig * 100 / gesamt)
				if p/5 != letzteAnzeige {
					letzteAnzeige = p / 5
					log(fmt.Sprintf("Download: %d%%  (%d / %d MB)", p, fertig>>20, gesamt>>20))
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

	zr, err := zip.OpenReader(zipPfad)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if strings.HasSuffix(strings.ToLower(zf.Name), "bin/ffmpeg.exe") {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			out, err := os.Create(ziel + ".tmp")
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
			return os.Rename(ziel+".tmp", ziel)
		}
	}
	return errors.New("ffmpeg.exe nicht im Download gefunden")
}

// ---------------- ffmpeg ausführen ----------------

func ff(ordner string, args ...string) error {
	alle := append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)
	cmd := exec.Command(ffmpegExe, alle...)
	cmd.Dir = ordner
	versteckeFenster(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg-Fehler: %v\n%s", err, letzte(stderr.String(), 1500))
	}
	return nil
}

var dauerMuster = regexp.MustCompile(`Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?)`)

func dauer(pfad string) (float64, error) {
	cmd := exec.Command(ffmpegExe, "-hide_banner", "-i", pfad)
	versteckeFenster(cmd)
	out, _ := cmd.CombinedOutput()
	m := dauerMuster.FindStringSubmatch(string(out))
	if m == nil {
		return 0, fmt.Errorf("Länge nicht lesbar: %s", filepath.Base(pfad))
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	s, _ := strconv.ParseFloat(m[3], 64)
	return float64(h*3600+mi*60) + s, nil
}

func stille(pfad string, sek float64) error {
	return ff("", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", fmt.Sprintf("%.2f", sek), "-c:a", "pcm_s16le", pfad)
}

// szeneClip: Bild + Ton -> Clip mit langsamem Zoom (abwechselnd rein/raus) und weichen Übergängen.
func szeneClip(bild, ton, ausgabe string, w, h, nr int) (float64, error) {
	td, err := dauer(ton)
	if err != nil {
		return 0, err
	}
	d := td + 0.5
	frames := int(d*float64(cfg.FPS)) + 1
	schritt := 0.18 / float64(frames)
	zoom := fmt.Sprintf("min(1+%.7f*on,1.18)", schritt)
	if nr%2 == 0 {
		zoom = fmt.Sprintf("max(1.18-%.7f*on,1.0)", schritt)
	}
	gw, gh := w*2, h*2
	filter := fmt.Sprintf("[0:v]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,"+
		"zoompan=z='%s':x='iw/2-(iw/zoom/2)':y='ih/2-(ih/zoom/2)':d=%d:s=%dx%d:fps=%d,"+
		"fade=t=in:st=0:d=0.25,fade=t=out:st=%.3f:d=0.3,format=yuv420p[v];[1:a]aresample=44100,apad[a]",
		gw, gh, gw, gh, zoom, frames, w, h, cfg.FPS, math.Max(d-0.3, 0))
	return d, ff("", "-i", bild, "-i", ton, "-filter_complex", filter, "-map", "[v]", "-map", "[a]",
		"-t", fmt.Sprintf("%.3f", d), "-r", strconv.Itoa(cfg.FPS), "-c:v", "libx264", "-preset", "veryfast", "-crf", "21",
		"-c:a", "aac", "-b:a", "160k", "-ac", "2", ausgabe)
}

func zusammenfuegen(clips []string, ausgabe string) error {
	liste := filepath.Join(filepath.Dir(ausgabe), "_clips.txt")
	var sb strings.Builder
	for _, c := range clips {
		abs, _ := filepath.Abs(c)
		abs = strings.ReplaceAll(filepath.ToSlash(abs), "'", `'\''`)
		sb.WriteString("file '" + abs + "'\n")
	}
	if err := os.WriteFile(liste, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	defer os.Remove(liste)
	return ff("", "-f", "concat", "-safe", "0", "-i", liste, "-c", "copy", ausgabe)
}

func musikDrunter(video, musik, ausgabe string) error {
	return ff("", "-i", video, "-stream_loop", "-1", "-i", musik, "-filter_complex",
		fmt.Sprintf("[1:a]volume=%.3f[m];[0:a][m]amix=inputs=2:duration=first:dropout_transition=0:normalize=0[a]", cfg.MusikLautstaerke),
		"-map", "0:v", "-map", "[a]", "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", ausgabe)
}

// ---------------- Untertitel ----------------

type Stueck struct {
	Start, Ende float64
	Text        string
}

func untertitelStuecke(texte []string, dauern []float64, proZeile int) []Stueck {
	var r []Stueck
	start := 0.0
	for i, text := range texte {
		woerter := strings.Fields(text)
		var teile []string
		for j := 0; j < len(woerter); j += proZeile {
			teile = append(teile, strings.Join(woerter[j:min(j+proZeile, len(woerter))], " "))
		}
		gesprochen := math.Max(dauern[i]-0.5, 0.5)
		gesamt := 0
		for _, t := range teile {
			gesamt += len([]rune(t))
		}
		if gesamt == 0 {
			gesamt = 1
		}
		t0 := start + 0.1
		for _, t := range teile {
			t1 := t0 + gesprochen*float64(len([]rune(t)))/float64(gesamt)
			r = append(r, Stueck{t0, t1, t})
			t0 = t1
		}
		start += dauern[i]
	}
	return r
}

func srtZeit(s float64) string {
	ms := int(math.Round(s * 1000))
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func schreibeSRT(stuecke []Stueck, pfad string) error {
	var sb strings.Builder
	for i, s := range stuecke {
		fmt.Fprintf(&sb, "%d\n%s --> %s\n%s\n\n", i+1, srtZeit(s.Start), srtZeit(s.Ende), s.Text)
	}
	return os.WriteFile(pfad, []byte(sb.String()), 0o644)
}

func findeSchrift() string {
	kandidaten := []string{
		`C:\Windows\Fonts\arialbd.ttf`, `C:\Windows\Fonts\segoeuib.ttf`, `C:\Windows\Fonts\arial.ttf`,
		"/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", "/System/Library/Fonts/Supplemental/Arial Bold.ttf",
	}
	if w := os.Getenv("WINDIR"); w != "" {
		kandidaten = append([]string{filepath.Join(w, "Fonts", "arialbd.ttf")}, kandidaten...)
	}
	for _, k := range kandidaten {
		if _, err := os.Stat(k); err == nil {
			return k
		}
	}
	return ""
}

func kopiere(von, nach string) error {
	d, err := os.ReadFile(von)
	if err != nil {
		return err
	}
	return os.WriteFile(nach, d, 0o644)
}

// untertitelEinbrennen schreibt die Untertitel fest ins Bild. Klappt das nicht, kommen sie als Spur ins Video.
func untertitelRein(video, ordner string, stuecke []Stueck, srt, ausgabe string, hoch bool, log Logger) string {
	if cfg.UntertitelEinbrennen {
		if err := einbrennen(video, ordner, stuecke, ausgabe, hoch); err == nil {
			return "eingebrannt"
		} else {
			log("! Einbrennen ging nicht, nehme Untertitel-Spur: " + kurz(err.Error(), 300))
		}
	}
	if err := ff("", "-i", video, "-i", srt, "-map", "0", "-map", "1", "-c", "copy", "-c:s", "mov_text", ausgabe); err == nil {
		return "als Spur"
	}
	_ = kopiere(video, ausgabe)
	return "nur als .srt-Datei"
}

func einbrennen(video, ordner string, stuecke []Stueck, ausgabe string, hoch bool) error {
	schrift := findeSchrift()
	if schrift == "" {
		return errors.New("keine Schriftart gefunden")
	}
	if err := kopiere(schrift, filepath.Join(ordner, "_schrift.ttf")); err != nil {
		return err
	}
	utDir := filepath.Join(ordner, "_ut")
	_ = os.MkdirAll(utDir, 0o755)
	defer os.RemoveAll(utDir)
	defer os.Remove(filepath.Join(ordner, "_schrift.ttf"))

	groesse, y := 44, "h-text_h-60"
	if hoch {
		groesse, y = 54, "h*0.70"
	}
	var teile []string
	for i, s := range stuecke {
		name := fmt.Sprintf("_ut/%04d.txt", i)
		if err := os.WriteFile(filepath.Join(ordner, name), []byte(s.Text), 0o644); err != nil {
			return err
		}
		teile = append(teile, fmt.Sprintf("drawtext=fontfile=_schrift.ttf:textfile=%s:expansion=none:fontsize=%d:"+
			"fontcolor=white:borderw=%d:bordercolor=black:x=(w-text_w)/2:y=%s:enable='between(t,%.2f,%.2f)'",
			name, groesse, groesse/10, y, s.Start, s.Ende))
	}
	if len(teile) == 0 {
		return errors.New("keine Untertitel")
	}
	vf := strings.Join(teile, ",")
	rel := func(p string) string { r, _ := filepath.Rel(ordner, p); return r }
	basis := []string{"-i", rel(video)}
	ende := []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "21", "-c:a", "copy", rel(ausgabe)}

	if len(vf) < 24000 {
		return ff(ordner, append(append(basis, "-vf", vf), ende...)...)
	}
	// Sehr lange Videos: Filter aus Datei laden (Windows-Befehlszeilen sind begrenzt)
	if err := os.WriteFile(filepath.Join(ordner, "_filter.txt"), []byte(vf), 0o644); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(ordner, "_filter.txt"))
	err := ff(ordner, append(append(basis, "-/vf", "_filter.txt"), ende...)...)
	if err != nil {
		err = ff(ordner, append(append(basis, "-filter_script:v", "_filter.txt"), ende...)...)
	}
	return err
}

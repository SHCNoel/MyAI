package main

// Neue Video-Maschine: Stimme -> Bilder -> Kamerafahrten -> Übergänge -> Untertitel -> Mastering -> Musik.

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

type VideoErgebnis struct {
	Pfad, Ordner, Titel, Poster string
	Script                      Script
}

type shot struct {
	bild  string
	dauer float64 // geplante Dauer im fertigen Video
}

const uebergang = 0.4

func macheVideo(thema string, sekunden int, stil string, hoch bool, sprache, recherche string, log Logger) (VideoErgebnis, error) {
	var leer VideoErgebnis
	if err := ffmpegBereit(log); err != nil {
		return leer, err
	}
	w, h := 1280, 720
	if hoch {
		w, h = 720, 1280
	}
	ordner := neuerOrdner(thema)
	teile := filepath.Join(ordner, "teile")
	_ = os.MkdirAll(teile, 0o755)

	// 1) Recherche + Script
	fakten := ""
	if recherche != "aus" {
		if q, err := recherchiere("Fakten für ein Video über: "+thema, log); err == nil {
			fakten = quellenText(q) + "\nNutze nur Fakten, die stimmen – am besten aus diesen Quellen (im gesprochenen Text keine [1]-Nummern)."
		} else {
			log("! Recherche ging nicht: " + err.Error())
		}
	}
	log("Schreibe Script ...")
	script, err := videoScript(thema, sekunden, stil, sprache, fakten)
	if err != nil {
		return leer, err
	}
	log(fmt.Sprintf("Script fertig: \"%s\" – %d Szenen", script.Titel, len(script.Szenen)))
	if d, err := json.MarshalIndent(script, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(ordner, "script.json"), d, 0o644)
	}
	var txt strings.Builder
	txt.WriteString(script.Titel + "\n\n")
	for i, s := range script.Szenen {
		fmt.Fprintf(&txt, "[Szene %d]\n%s\n(Bild: %s)\n\n", i+1, s.Text, s.Bild)
	}
	_ = os.WriteFile(filepath.Join(ordner, "script.txt"), []byte(txt.String()), 0o644)

	// 2) Stimme für alle Szenen
	n := len(script.Szenen)
	toene := make([]string, n)
	planung := make([]float64, n)
	var alleWoerter []Wort
	var szenenStart []float64
	zeit := 0.0
	stimmeName := ""
	for i, sz := range script.Szenen {
		log(fmt.Sprintf("Stimme %d/%d ...", i+1, n))
		basis := filepath.Join(teile, fmt.Sprintf("stimme_%02d", i+1))
		ton, name, woerter, err := sprichMit(sz.Text, basis, nil)
		if err != nil {
			log("! Stimme ging nicht: " + kurz(err.Error(), 250))
			ton = basis + "_stumm.wav"
			if err := stille(ton, math.Max(2.5, float64(len(strings.Fields(sz.Text)))/2.4)); err != nil {
				return leer, err
			}
		}
		stimmeName = name
		d, err := dauer(ton)
		if err != nil {
			return leer, err
		}
		if woerter == nil {
			woerter = woerterSchaetzen(sz.Text, 0, d)
		}
		toene[i] = ton
		planung[i] = d + 0.3
		szenenStart = append(szenenStart, zeit)
		for _, wo := range woerter {
			alleWoerter = append(alleWoerter, Wort{wo.Text, wo.Start + zeit, wo.Dauer})
		}
		zeit += planung[i]
	}
	if stimmeName != "" {
		log("Stimme: " + stimmeName)
	}

	// 3) Bilder – bei langen Szenen zwei Einstellungen
	seed := rand.IntN(900000) + 1
	var shots []shot
	poster := ""
	winkel := []string{"", ", close-up detail shot, different camera angle", ", wide establishing shot"}
	for i, sz := range script.Szenen {
		anzahl := 1
		if planung[i] > 5.5 && sdArtGeht != "cpu" {
			anzahl = 2
		}
		for k := 0; k < anzahl; k++ {
			log(fmt.Sprintf("Szene %d/%d: Bild %d malen ...", i+1, n, k+1))
			prompt := sz.Bild + winkel[k%len(winkel)] + ", " + script.Bildstil + ", highly detailed, no text"
			bild, quelle := erstelleBild(prompt, filepath.Join(teile, fmt.Sprintf("bild_%02d_%d", i+1, k+1)), w, h, seed+i*10+k, log)
			if quelle == "platzhalter" && i == 0 && k == 0 {
				log("! Ohne Bild-KI werden Farbflächen benutzt")
			}
			if poster == "" {
				poster = bild
			}
			shots = append(shots, shot{bild, planung[i] / float64(anzahl)})
		}
	}

	// 4) Kamerafahrten pro Bild
	var clips []string
	for i, s := range shots {
		log(fmt.Sprintf("Kamerafahrt %d/%d ...", i+1, len(shots)))
		laenge := s.dauer
		if i < len(shots)-1 {
			laenge += uebergang
		}
		clip := filepath.Join(teile, fmt.Sprintf("shot_%02d.mp4", i+1))
		if err := kamerafahrt(s.bild, clip, laenge, w, h, i); err != nil {
			return leer, err
		}
		clips = append(clips, clip)
	}

	// 5) Übergänge
	log("Weiche Übergänge ...")
	bildspur := filepath.Join(ordner, "_bild.mp4")
	if err := uebergaenge(clips, shots, bildspur); err != nil {
		log("! Übergänge gingen nicht, nehme harte Schnitte: " + kurz(err.Error(), 200))
		if err := zusammenfuegen(clips, bildspur); err != nil {
			return leer, err
		}
	}
	defer os.Remove(bildspur)

	// 6) Tonspur der Stimme
	log("Stimme abmischen ...")
	stimmspur := filepath.Join(ordner, "_stimme.wav")
	if err := stimmspurBauen(toene, planung, stimmspur); err != nil {
		return leer, err
	}
	defer os.Remove(stimmspur)

	// 7) Musik
	musik := musikFinden()
	if musik == "" && !cfg.AutoMusikAus {
		auto := filepath.Join(ordner, "_musik.wav")
		if err := autoMusik(auto, zeit+1); err == nil {
			musik = auto
			defer os.Remove(auto)
			log("Hintergrundmusik komponiert")
		}
	} else if musik != "" {
		log("Musik: " + filepath.Base(musik))
	}

	// 8) Untertitel + alles zusammen
	log("Untertitel & Endmischung ...")
	proZeile := 5
	if hoch {
		proZeile = 3
	}
	_ = schreibeSRT(stueckeAusWoertern(alleWoerter, szenenStart, proZeile), filepath.Join(ordner, "untertitel.srt"))
	ass := filepath.Join(ordner, "_untertitel.ass")
	_ = schreibeASS(ass, w, h, hoch, script.Titel, alleWoerter, szenenStart, proZeile)
	defer os.Remove(ass)
	final := filepath.Join(ordner, slug(script.Titel, 60)+".mp4")
	if err := endmischung(bildspur, stimmspur, musik, ass, final, zeit, true); err != nil {
		log("! Untertitel-Stil ging nicht, nehme einfache Untertitel")
		ohne := filepath.Join(ordner, "_ohne_ut.mp4")
		if err := endmischung(bildspur, stimmspur, musik, "", ohne, zeit, false); err != nil {
			return leer, err
		}
		defer os.Remove(ohne)
		untertitelRein(ohne, ordner, stueckeAusWoertern(alleWoerter, szenenStart, proZeile), filepath.Join(ordner, "untertitel.srt"), final, hoch, log)
	}
	return VideoErgebnis{final, ordner, script.Titel, poster, script}, nil
}

// kamerafahrt macht aus einem Bild einen Clip mit Zoom oder Schwenk.
func kamerafahrt(bild, aus string, laenge float64, w, h, nr int) error {
	frames := int(laenge*float64(cfg.FPS)) + 1
	s := 0.16 / float64(frames)
	F := float64(frames)
	var z, x, y string
	mitte := "ih/2-(ih/zoom/2)"
	switch nr % 4 {
	case 0:
		z, x, y = fmt.Sprintf("min(1+%.7f*on,1.16)", s), "iw/2-(iw/zoom/2)", mitte
	case 1:
		z, x, y = fmt.Sprintf("max(1.16-%.7f*on,1.0)", s), "iw/2-(iw/zoom/2)", mitte
	case 2:
		z, x, y = "1.14", fmt.Sprintf("(iw-iw/zoom)*on/%.0f", F), mitte
	default:
		z, x, y = "1.14", fmt.Sprintf("(iw-iw/zoom)*(1-on/%.0f)", F), mitte
	}
	gw, gh := w*2, h*2
	filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,"+
		"zoompan=z='%s':x='%s':y='%s':d=%d:s=%dx%d:fps=%d,eq=contrast=1.04:saturation=1.08,vignette=PI/6,format=yuv420p",
		gw, gh, gw, gh, z, x, y, frames, w, h, cfg.FPS)
	return ff("", "-i", bild, "-vf", filter, "-frames:v", fmt.Sprint(frames), "-r", fmt.Sprint(cfg.FPS),
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-an", aus)
}

var uebergangsArten = []string{"fade", "smoothleft", "fade", "circleopen", "fade", "slideup", "fade", "smoothright"}

// uebergaenge verbindet alle Clips mit weichen Übergängen.
func uebergaenge(clips []string, shots []shot, aus string) error {
	if len(clips) == 1 {
		return kopiere(clips[0], aus)
	}
	var args []string
	var f strings.Builder
	for i, c := range clips {
		args = append(args, "-i", c)
		fmt.Fprintf(&f, "[%d:v]settb=AVTB,fps=%d,format=yuv420p[c%d];", i, cfg.FPS, i)
	}
	offset := 0.0
	vor := "c0"
	for i := 1; i < len(clips); i++ {
		offset += shots[i-1].dauer
		ziel := fmt.Sprintf("x%d", i)
		if i == len(clips)-1 {
			ziel = "v"
		}
		fmt.Fprintf(&f, "[%s][c%d]xfade=transition=%s:duration=%.2f:offset=%.3f[%s];", vor, i, uebergangsArten[(i-1)%len(uebergangsArten)], uebergang, offset, ziel)
		vor = ziel
	}
	filter := strings.TrimSuffix(f.String(), ";")
	args = append(args, "-filter_complex", filter, "-map", "[v]", "-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-an", aus)
	return ff("", args...)
}

// stimmspurBauen legt alle Szenen-Stimmen hintereinander, jede auf ihre geplante Länge.
func stimmspurBauen(toene []string, planung []float64, aus string) error {
	var args []string
	var f strings.Builder
	for i, t := range toene {
		args = append(args, "-i", t)
		fmt.Fprintf(&f, "[%d:a]aresample=44100,aformat=channel_layouts=mono,apad,atrim=0:%.3f[s%d];", i, planung[i], i)
	}
	for i := range toene {
		fmt.Fprintf(&f, "[s%d]", i)
	}
	fmt.Fprintf(&f, "concat=n=%d:v=0:a=1[a]", len(toene))
	args = append(args, "-filter_complex", f.String(), "-map", "[a]", "-c:a", "pcm_s16le", aus)
	return ff("", args...)
}

// autoMusik komponiert eine ruhige Hintergrund-Fläche (Akkorde Am–F–C–G), ganz ohne fremde Dateien.
func autoMusik(aus string, laenge float64) error {
	akkorde := [][3]float64{{220.00, 261.63, 329.63}, {174.61, 220.00, 261.63}, {196.00, 261.63, 329.63}, {196.00, 246.94, 293.66}}
	ton := func(k int) string {
		return fmt.Sprintf("if(lt(mod(t,16),4),%.2f,if(lt(mod(t,16),8),%.2f,if(lt(mod(t,16),12),%.2f,%.2f)))", akkorde[0][k], akkorde[1][k], akkorde[2][k], akkorde[3][k])
	}
	hulle := "pow(sin(PI*mod(t,4)/4),1.6)"
	expr := fmt.Sprintf("0.16*%s*(sin(2*PI*(%s)*t)+0.8*sin(2*PI*(%s)*t)+0.6*sin(2*PI*(%s)*t)+0.5*sin(PI*(%s)*t)+0.25*sin(2*PI*(%s)*1.004*t))",
		hulle, ton(0), ton(1), ton(2), ton(0), ton(0))
	return ff("", "-f", "lavfi", "-i", fmt.Sprintf("aevalsrc='%s':s=44100:d=%.2f", expr, laenge),
		"-af", "lowpass=f=1600,aecho=0.8:0.6:180|360:0.35|0.2,afade=t=in:d=1.5,afade=t=out:st="+fmt.Sprintf("%.2f", math.Max(laenge-2.5, 0))+":d=2.5",
		"-ac", "2", "-c:a", "pcm_s16le", aus)
}

// endmischung: Bild + gemasterte Stimme + (geduckte) Musik + Untertitel.
func endmischung(bildspur, stimme, musik, ass, aus string, laenge float64, mitASS bool) error {
	ordner := filepath.Dir(aus)
	rel := func(p string) string {
		if r, err := filepath.Rel(ordner, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
		a, _ := filepath.Abs(p)
		return a
	}
	args := []string{"-i", rel(bildspur), "-i", rel(stimme)}
	var f strings.Builder
	f.WriteString("[1:a]highpass=f=70,lowpass=f=12000,acompressor=threshold=-20dB:ratio=3:attack=5:release=150:makeup=2," +
		"loudnorm=I=-16:TP=-1.5:LRA=11,aresample=44100,aformat=channel_layouts=stereo[st];")
	if musik != "" {
		args = append(args, "-stream_loop", "-1", "-i", rel(musik))
		fmt.Fprintf(&f, "[st]asplit=2[st1][st2];[2:a]aresample=44100,aformat=channel_layouts=stereo,volume=%.3f[m];"+
			"[m][st2]sidechaincompress=threshold=0.03:ratio=8:attack=20:release=400[md];"+
			"[st1][md]amix=inputs=2:duration=first:dropout_transition=0:normalize=0[a];", math.Max(cfg.MusikLautstaerke, 0.02)*1.6)
	} else {
		f.WriteString("[st]anull[a];")
	}
	if mitASS && ass != "" {
		schrift := findeSchrift()
		if schrift == "" {
			return fmt.Errorf("keine Schrift")
		}
		if err := kopiere(schrift, filepath.Join(ordner, "_schrift.ttf")); err != nil {
			return err
		}
		defer os.Remove(filepath.Join(ordner, "_schrift.ttf"))
		fmt.Fprintf(&f, "[0:v]ass=%s:fontsdir=.[v]", filepath.Base(ass))
	} else {
		f.WriteString("[0:v]null[v]")
	}
	args = append(args, "-filter_complex", f.String(), "-map", "[v]", "-map", "[a]", "-t", fmt.Sprintf("%.3f", laenge),
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", rel(aus))
	return ff(ordner, args...)
}

// ---------------- Untertitel ----------------

type wortGruppe struct {
	woerter []Wort
}

func gruppiere(woerter []Wort, szenenStart []float64, proZeile int) []wortGruppe {
	var r []wortGruppe
	var akt []Wort
	szene := func(t float64) int {
		k := 0
		for i, s := range szenenStart {
			if t >= s-0.01 {
				k = i
			}
		}
		return k
	}
	for i, w := range woerter {
		if len(akt) > 0 {
			letztes := akt[len(akt)-1]
			if len(akt) >= proZeile || szene(w.Start) != szene(letztes.Start) || w.Start-(letztes.Start+letztes.Dauer) > 0.6 ||
				strings.ContainsAny(letztes.Text[len(letztes.Text)-1:], ".,!?;:") {
				r = append(r, wortGruppe{akt})
				akt = nil
			}
		}
		akt = append(akt, w)
		if i == len(woerter)-1 {
			r = append(r, wortGruppe{akt})
		}
	}
	return r
}

func stueckeAusWoertern(woerter []Wort, szenenStart []float64, proZeile int) []Stueck {
	var r []Stueck
	for _, g := range gruppiere(woerter, szenenStart, proZeile) {
		var t []string
		for _, w := range g.woerter {
			t = append(t, w.Text)
		}
		l := g.woerter[len(g.woerter)-1]
		r = append(r, Stueck{g.woerter[0].Start, l.Start + l.Dauer + 0.05, strings.Join(t, " ")})
	}
	return r
}

func assZeit(s float64) string {
	if s < 0 {
		s = 0
	}
	cs := int(math.Round(s * 100))
	return fmt.Sprintf("%d:%02d:%02d.%02d", cs/360000, cs/6000%60, cs/100%60, cs%100)
}

func assText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '{' || r == '}' || r == '\\' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return s
}

func schriftName() string {
	s := strings.ToLower(filepath.Base(findeSchrift()))
	switch {
	case strings.HasPrefix(s, "segoe"):
		return "Segoe UI"
	case strings.HasPrefix(s, "dejavu"):
		return "DejaVu Sans"
	}
	return "Arial"
}

// schreibeASS schreibt Untertitel im TikTok-Stil: das gerade gesprochene Wort leuchtet gelb.
func schreibeASS(pfad string, w, h int, hoch bool, titel string, woerter []Wort, szenenStart []float64, proZeile int) error {
	fs, ol, mv, tfs, tmv := 50, 4, 60, 62, 46
	if hoch {
		fs, ol, mv, tfs, tmv = 62, 5, 330, 64, 200
	}
	name := schriftName()
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Script Info]\nScriptType: v4.00+\nPlayResX: %d\nPlayResY: %d\nWrapStyle: 0\nScaledBorderAndShadow: yes\n\n", w, h)
	sb.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&sb, "Style: Wort,%s,%d,&H00FFFFFF,&H00FFFFFF,&H00101010,&H78000000,-1,0,0,0,100,100,0,0,1,%d,2,2,%d,%d,%d,1\n", name, fs, ol, w/14, w/14, mv)
	fmt.Fprintf(&sb, "Style: Titel,%s,%d,&H00FFFFFF,&H00FFFFFF,&H00101010,&H96000000,-1,0,0,0,100,100,0,0,1,%d,3,8,%d,%d,%d,1\n\n", name, tfs, ol+1, w/12, w/12, tmv)
	sb.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	if strings.TrimSpace(titel) != "" {
		fmt.Fprintf(&sb, "Dialogue: 1,%s,%s,Titel,,0,0,0,,{\\fad(250,450)\\fscx90\\fscy90\\t(0,300,\\fscx100\\fscy100)}%s\n", assZeit(0.1), assZeit(2.9), assText(titel))
	}
	gruppen := gruppiere(woerter, szenenStart, proZeile)
	for gi, g := range gruppen {
		for j, wo := range g.woerter {
			ende := wo.Start + wo.Dauer
			if j < len(g.woerter)-1 {
				ende = g.woerter[j+1].Start
			} else {
				ende += 0.12
				if gi < len(gruppen)-1 && ende > gruppen[gi+1].woerter[0].Start {
					ende = gruppen[gi+1].woerter[0].Start // nie zwei Untertitel gleichzeitig
				}
			}
			if ende <= wo.Start {
				ende = wo.Start + 0.05
			}
			var t strings.Builder
			if j == 0 {
				t.WriteString("{\\fscx86\\fscy86\\t(0,110,\\fscx100\\fscy100)}")
			}
			for k, x := range g.woerter {
				if k > 0 {
					t.WriteString(" ")
				}
				if k == j {
					t.WriteString("{\\c&H00E1FF&}" + assText(x.Text) + "{\\c&HFFFFFF&}")
				} else {
					t.WriteString(assText(x.Text))
				}
			}
			fmt.Fprintf(&sb, "Dialogue: 0,%s,%s,Wort,,0,0,0,,%s\n", assZeit(wo.Start), assZeit(ende), t.String())
		}
	}
	return os.WriteFile(pfad, []byte(sb.String()), 0o644)
}

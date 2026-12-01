package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var reSatzEnde = regexp.MustCompile(`([.!?…]+["“”»«]?)\s+`)

// saetzeTeilen zerlegt Text in Sätze (lange Sätze zusätzlich an Kommas).
func saetzeTeilen(text string) []string {
	text = strings.TrimSpace(strings.Join(strings.Fields(text), " "))
	if text == "" {
		return nil
	}
	roh := reSatzEnde.ReplaceAllString(text, "$1\n")
	var r []string
	for _, s := range strings.Split(roh, "\n") {
		s = strings.TrimSpace(s)
		for utf8.RuneCountInString(s) > 220 {
			i := strings.LastIndex(s[:min(len(s), 200)], ", ")
			if i < 40 {
				break
			}
			r = append(r, s[:i+1])
			s = strings.TrimSpace(s[i+1:])
		}
		if s != "" {
			r = append(r, s)
		}
	}
	return r
}

// woerterSchaetzen verteilt die Dauer eines Satzes auf seine Wörter (nach Länge).
func woerterSchaetzen(satz string, start, dauer float64) []Wort {
	ws := strings.Fields(satz)
	if len(ws) == 0 {
		return nil
	}
	gewicht := func(w string) float64 { return float64(utf8.RuneCountInString(w)) + 2.5 }
	summe := 0.0
	for _, w := range ws {
		summe += gewicht(w)
	}
	nutz := dauer * 0.92 // am Satzende ist meist kurz Stille
	t := start + dauer*0.03
	var r []Wort
	for _, w := range ws {
		d := nutz * gewicht(w) / summe
		r = append(r, Wort{w, t, d})
		t += d
	}
	return r
}

// piperSzene spricht einen Szenentext (Satz für Satz) und gibt eine WAV + Wort-Zeiten zurück.
func piperSzene(text, basis string) (string, []Wort, error) {
	saetze := saetzeTeilen(text)
	if len(saetze) == 0 {
		return "", nil, errors.New("kein Text")
	}
	dir := basis + "_saetze"
	_ = os.MkdirAll(dir, 0o755)
	defer os.RemoveAll(dir)
	pfade, err := piperSprich(saetze, dir)
	if err != nil {
		return "", nil, err
	}
	const pause = 0.14
	var woerter []Wort
	var args []string
	var filter strings.Builder
	start := 0.0
	for i, p := range pfade {
		d, err := dauer(p)
		if err != nil {
			return "", nil, err
		}
		woerter = append(woerter, woerterSchaetzen(saetze[i], start, d)...)
		start += d + pause
		args = append(args, "-i", p)
		fmt.Fprintf(&filter, "[%d:a]aresample=44100,apad=pad_dur=%.2f[s%d];", i, pause, i)
	}
	for i := range pfade {
		fmt.Fprintf(&filter, "[s%d]", i)
	}
	fmt.Fprintf(&filter, "concat=n=%d:v=0:a=1[a]", len(pfade))
	aus := basis + ".wav"
	args = append(args, "-filter_complex", filter.String(), "-map", "[a]", "-ac", "1", "-c:a", "pcm_s16le", aus)
	if err := ff("", args...); err != nil {
		return "", nil, err
	}
	_ = filepath.Base(aus)
	return aus, woerter, nil
}

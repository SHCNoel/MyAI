package main

// Anhänge: Text aus Dateien holen (Text, Code, Word, HTML, PDF, Roblox-Dateien ...).

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reWordAbsatz = regexp.MustCompile(`</w:p>`)
	rePdfStream  = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	rePdfTj      = regexp.MustCompile(`(?s)\((.*?)\)\s*Tj|\[(.*?)\]\s*TJ`)
	rePdfKlammer = regexp.MustCompile(`(?s)\((.*?)\)`)
)

func textAusDatei(name string, daten []byte) (string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".docx":
		zr, err := zip.NewReader(bytes.NewReader(daten), int64(len(daten)))
		if err != nil {
			return "", err
		}
		for _, f := range zr.File {
			if f.Name == "word/document.xml" {
				rc, err := f.Open()
				if err != nil {
					return "", err
				}
				x, _ := io.ReadAll(rc)
				rc.Close()
				return strings.TrimSpace(ohneTagsZeilen(reWordAbsatz.ReplaceAllString(string(x), "\n"))), nil
			}
		}
		return "", errors.New("Word-Datei ohne Text")
	case ".html", ".htm":
		return htmlZuText(string(daten)), nil
	case ".pdf":
		t := pdfText(daten)
		if len([]rune(t)) < 40 {
			return "", errors.New("aus diesem PDF konnte kein Text gelesen werden (eingescannt?) – kopier den Text am besten direkt in den Chat")
		}
		return t, nil
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".mp4", ".mp3", ".wav", ".exe", ".zip", ".rbxl", ".rbxm":
		return "", errors.New("diese Dateiart kann ich nicht lesen (nur Text, Code, Word, PDF, HTML, .rbxmx)")
	}
	if !utf8.Valid(daten) {
		// Windows-1252 grob umwandeln
		r := make([]rune, len(daten))
		for i, b := range daten {
			r[i] = rune(b)
		}
		daten = []byte(string(r))
	}
	t := strings.ReplaceAll(string(daten), "\r\n", "\n")
	druckbar := 0
	for _, c := range t {
		if unicode.IsPrint(c) || unicode.IsSpace(c) {
			druckbar++
		}
	}
	if len(t) > 0 && float64(druckbar)/float64(utf8.RuneCountInString(t)) < 0.85 {
		return "", errors.New("das sieht nicht nach Text aus")
	}
	return t, nil
}

func ohneTagsZeilen(s string) string {
	var r []string
	for _, z := range strings.Split(s, "\n") {
		if t := ohneTags(z); t != "" {
			r = append(r, t)
		}
	}
	return strings.Join(r, "\n")
}

// pdfText: einfache Text-Extraktion für normale (nicht gescannte) PDFs.
func pdfText(daten []byte) string {
	var sb strings.Builder
	for _, m := range rePdfStream.FindAllSubmatch(daten, -1) {
		inhalt := m[1]
		if zr, err := zlib.NewReader(bytes.NewReader(inhalt)); err == nil {
			if d, err := io.ReadAll(io.LimitReader(zr, 20<<20)); err == nil || len(d) > 0 {
				inhalt = d
			}
			zr.Close()
		}
		for _, t := range rePdfTj.FindAllSubmatch(inhalt, -1) {
			if len(t[1]) > 0 {
				sb.Write(pdfString(t[1]))
			} else {
				for _, k := range rePdfKlammer.FindAllSubmatch(t[2], -1) {
					sb.Write(pdfString(k[1]))
				}
			}
			sb.WriteByte(' ')
		}
		sb.WriteByte('\n')
	}
	t := sb.String()
	druckbar := 0
	for _, c := range t {
		if unicode.IsLetter(c) || unicode.IsSpace(c) || unicode.IsPunct(c) || unicode.IsDigit(c) {
			druckbar++
		}
	}
	if len(t) == 0 || float64(druckbar)/float64(utf8.RuneCountInString(t)) < 0.8 {
		return ""
	}
	return strings.TrimSpace(reZeilen.ReplaceAllString(reLeer.ReplaceAllString(t, " "), "\n\n"))
}

func pdfString(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte(`\(`), []byte("("))
	b = bytes.ReplaceAll(b, []byte(`\)`), []byte(")"))
	b = bytes.ReplaceAll(b, []byte(`\n`), []byte(" "))
	// Latin-1 nach UTF-8
	r := make([]rune, 0, len(b))
	for _, c := range b {
		r = append(r, rune(c))
	}
	return []byte(string(r))
}

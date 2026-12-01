package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var httpClient = &http.Client{}

type antwort struct {
	Daten  []byte
	Status int
	Typ    string
}

func httpAnfrage(methode, url string, header map[string]string, body any, timeout time.Duration) (antwort, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return antwort{}, err
		}
		rdr = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, methode, url, rdr)
	if err != nil {
		return antwort{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "KI-Studio/"+VERSION)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return antwort{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return antwort{data, resp.StatusCode, resp.Header.Get("Content-Type")}, err
}

// kurzerFehler macht Netzwerk-Fehler lesbar (ohne lange Adressen).
func kurzerFehler(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "no such host"), strings.Contains(s, "dial tcp"):
		return "keine Verbindung (Internet oder Server weg)"
	case strings.Contains(s, "Forbidden"):
		return "Zugriff verweigert"
	case strings.Contains(s, "deadline exceeded"), strings.Contains(s, "Timeout"):
		return "Zeitüberschreitung"
	}
	return kurz(s, 160)
}

func kurz(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func letzte(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

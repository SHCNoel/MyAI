//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func versteckeFenster(cmd *exec.Cmd) {}

func ordnerOeffnen(pfad string) {
	if p, err := exec.LookPath("xdg-open"); err == nil {
		_ = exec.Command(p, pfad).Start()
	}
}

func arbeitsspeicherGB() float64 { return 16 }

func imBrowserOeffnen(u string) { ordnerOeffnen(u) }

func keinKonsolenFenster(cmd *exec.Cmd) {}

func laufwerke() []Laufwerk { return []Laufwerk{{"/", "/", freierPlatzGB("/")}} }

func freierPlatzGB(pfad string) float64 {
	for pfad != "" && !existiert(pfad) {
		pfad = filepath.Dir(pfad)
	}
	var s syscall.Statfs_t
	if syscall.Statfs(pfad, &s) != nil {
		return 0
	}
	return float64(s.Bavail) * float64(s.Bsize) / (1 << 30)
}

func zeigeFehler(text string) { fmt.Fprintln(os.Stderr, text) }

func appFensterOeffnen(adresse string) {
	fmt.Println("KI-Studio läuft auf", adresse)
	ordnerOeffnen(adresse)
	wartenBisGeschlossen()
}

func verknuepfungenErstellen() error { return nil }

func fensterStarten(adresse string) int { return 1 }

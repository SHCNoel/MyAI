//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

func versteckeFenster(cmd *exec.Cmd) {}

func ordnerOeffnen(pfad string) {
	if p, err := exec.LookPath("xdg-open"); err == nil {
		_ = exec.Command(p, pfad).Start()
	}
}

func arbeitsspeicherGB() float64 { return 16 }

func zeigeFehler(text string) { fmt.Fprintln(os.Stderr, text) }

func appFensterOeffnen(adresse string) {
	fmt.Println("KI-Studio läuft auf", adresse)
	ordnerOeffnen(adresse)
	wartenBisGeschlossen()
}

func verknuepfungenErstellen() error { return nil }

//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

func versteckeFenster(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func arbeitsspeicherGB() float64 {
	var m struct {
		Laenge, Last                                         uint32
		Total, Frei, PageTotal, PageFrei, VTotal, VFrei, Ext uint64
	}
	m.Laenge = uint32(unsafe.Sizeof(m))
	r, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 8
	}
	return float64(m.Total) / (1 << 30)
}

func keinKonsolenFenster(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}

func laufwerke() []Laufwerk {
	var r []Laufwerk
	maske, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetLogicalDrives").Call()
	for i := 0; i < 26; i++ {
		if maske&(1<<i) == 0 {
			continue
		}
		p := string(rune('A'+i)) + `:\`
		typ, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(p))))
		if typ != 2 && typ != 3 { // nur Festplatten und USB-Laufwerke
			continue
		}
		frei := freierPlatzGB(p)
		if frei <= 0 {
			continue
		}
		r = append(r, Laufwerk{p, p[:2], frei})
	}
	return r
}

func freierPlatzGB(pfad string) float64 {
	for pfad != "" && !existiert(pfad) {
		neu := filepath.Dir(pfad)
		if neu == pfad {
			break
		}
		pfad = neu
	}
	p, err := syscall.UTF16PtrFromString(pfad)
	if err != nil {
		return 0
	}
	var frei, gesamt, ganzFrei uint64
	r, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&frei)), uintptr(unsafe.Pointer(&gesamt)), uintptr(unsafe.Pointer(&ganzFrei)))
	if r == 0 {
		return 0
	}
	return float64(frei) / (1 << 30)
}

func imBrowserOeffnen(u string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

func ordnerOeffnen(pfad string) {
	_ = exec.Command("explorer", pfad).Start()
}

func zeigeFehler(text string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("KI-Studio")
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10)
}

func findeBrowser() string {
	var kandidaten []string
	for _, basis := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		if basis == "" {
			continue
		}
		kandidaten = append(kandidaten,
			filepath.Join(basis, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(basis, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(basis, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"))
	}
	for _, k := range kandidaten {
		if _, err := os.Stat(k); err == nil {
			return k
		}
	}
	return ""
}

// appFensterOeffnen öffnet die App in einem echten Fenster (WebView2). Klappt das nicht, Edge-App-Modus.
func appFensterOeffnen(adresse string) {
	if exe, err := os.Executable(); err == nil && os.Getenv("KISTUDIO_KEIN_WEBVIEW") == "" {
		cmd := exec.Command(exe, "--fenster", adresse)
		cmd.Env = append(os.Environ(), "KISTUDIO_DIR="+appDir)
		if err := cmd.Start(); err == nil {
			fensterProzess = cmd.Process
			err = cmd.Wait()
			if err == nil {
				return // Fenster normal geschlossen
			}
			fehlerLoggen("Fenster: " + err.Error() + " – nehme Edge-App-Modus")
		}
	}
	edgeFenster(adresse)
}

func edgeFenster(adresse string) {
	browser := findeBrowser()
	if browser == "" {
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", adresse).Start()
		wartenBisGeschlossen()
		return
	}
	profil := filepath.Join(os.Getenv("LOCALAPPDATA"), "KI-Studio", "fenster")
	_ = os.MkdirAll(profil, 0o755)
	if _, err := os.Stat(filepath.Join(profil, "Local State")); err != nil {
		_ = os.WriteFile(filepath.Join(profil, "Local State"), []byte(`{"background_mode":{"enabled":false}}`), 0o644)
	}
	cmd := exec.Command(browser,
		"--app="+adresse,
		"--user-data-dir="+profil,
		"--window-size=1280,860",
		"--no-first-run", "--no-default-browser-check", "--disable-sync",
		"--disable-features=Translate,msEdgeSidebarV2,msUndersideButton,EdgeCollections",
	)
	start := time.Now()
	if err := cmd.Start(); err == nil {
		fensterProzess = cmd.Process
	}
	if cmd.Process == nil {
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", adresse).Start()
		wartenBisGeschlossen()
		return
	}
	fensterZu := make(chan struct{})
	go func() { _ = cmd.Wait(); close(fensterZu) }()
	signal := make(chan struct{})
	go func() { wartenBisGeschlossen(); close(signal) }()

	select {
	case <-fensterZu:
		if time.Since(start) < 4*time.Second {
			// Fenster wurde an einen schon laufenden Browser übergeben -> auf Lebenszeichen achten
			<-signal
		}
	case <-signal:
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
}

const verknuepfungSkript = `param($exe, $ico, $name)
$ws = New-Object -ComObject WScript.Shell
foreach ($ordner in @([Environment]::GetFolderPath('Desktop'), [Environment]::GetFolderPath('Programs'))) {
  if ($ordner) {
    $l = $ws.CreateShortcut((Join-Path $ordner ($name + '.lnk')))
    $l.TargetPath = $exe
    $l.WorkingDirectory = (Split-Path $exe)
    $l.IconLocation = $ico + ',0'
    $l.Description = 'KI-Studio – deine eigene KI'
    $l.Save()
  }
}
`

func verknuepfungenErstellen() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ico := filepath.Join(appDir, "KI-Studio.ico")
	if err := os.WriteFile(ico, iconICO(), 0o644); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "kistudio")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ps1 := filepath.Join(tmp, "v.ps1")
	// Mit BOM, damit PowerShell die Umlaute richtig liest
	if err := os.WriteFile(ps1, append([]byte{0xEF, 0xBB, 0xBF}, []byte(verknuepfungSkript)...), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ps1, exe, ico, "KI-Studio")
	versteckeFenster(cmd)
	return cmd.Run()
}

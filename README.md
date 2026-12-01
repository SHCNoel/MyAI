# MyAI (KI-Studio)

Eigene KI-App für Windows – läuft **komplett lokal** auf dem PC, ohne fremde KI-Dienste und ohne Keys.

| Teil | Programm (lokal) |
|---|---|
| Gehirn | Ollama + Qwen3 (Grösse passend zum Arbeitsspeicher) |
| Stimme | Piper + Thorsten-Stimme |
| Bilder | stable-diffusion.cpp + SD-Turbo |
| Videoschnitt | ffmpeg |
| Recherche | DuckDuckGo / Wikipedia (Websuche, keine KI) |

- `app/` – Quellcode (Go, Oberfläche in `app/ui/index.html`)
- Jede Änderung an `app/` startet den **Selbsttest auf Windows** (richtet alles ein und probiert Chat, Recherche, Code, Bild, Stimme, Video und Fenster aus).
- Ist der Selbsttest grün, wird automatisch eine **Release** gebaut; die App aktualisiert sich daraus selbst.
- Neue Version: `VERSION` in `app/main.go` hochzählen.

package main

// Stimme: Microsoft-Edge-Neuralstimmen (gratis, Internet) mit Ersatz durch die
// eingebaute Windows-Stimme, falls Edge nicht erreichbar ist.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	edgeToken   = "6A5AA1D4EAFF4E9FB37E23D68491D6F4"
	edgeVersion = "130.0.2849.68"
)

var edgeSkew int64

func secMsGec() string {
	t := time.Now().Unix() + edgeSkew + 11644473600
	t -= t % 300
	t *= 10000000
	h := sha256.Sum256([]byte(fmt.Sprintf("%d%s", t, edgeToken)))
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

func zufallsHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------- Mini-WebSocket-Client ----------------

type wsConn struct {
	c  net.Conn
	br *bufio.Reader
}

func wsVerbinden(roh string, header [][2]string) (*wsConn, *http.Response, error) {
	u, err := url.Parse(roh)
	if err != nil {
		return nil, nil, err
	}
	host := u.Hostname()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", host+":443", &tls.Config{ServerName: host})
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(90 * time.Second))
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", u.RequestURI(), host, base64.StdEncoding.EncodeToString(key))
	for _, h := range header {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != 101 {
		conn.Close()
		return nil, resp, fmt.Errorf("Verbindung abgelehnt (HTTP %d)", resp.StatusCode)
	}
	return &wsConn{conn, br}, resp, nil
}

func (w *wsConn) senden(opcode byte, daten []byte) error {
	hdr := []byte{0x80 | opcode}
	n := len(daten)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		l := make([]byte, 8)
		binary.BigEndian.PutUint64(l, uint64(n))
		hdr = append(append(hdr, 0x80|127), l...)
	}
	maske := make([]byte, 4)
	_, _ = rand.Read(maske)
	hdr = append(hdr, maske...)
	m := make([]byte, n)
	for i := range daten {
		m[i] = daten[i] ^ maske[i%4]
	}
	_, err := w.c.Write(append(hdr, m...))
	return err
}

func (w *wsConn) lesen() (byte, []byte, error) {
	var typ byte
	var nachricht []byte
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(w.br, h); err != nil {
			return 0, nil, err
		}
		fin, op, maskiert := h[0]&0x80 != 0, h[0]&0x0f, h[1]&0x80 != 0
		n := uint64(h[1] & 0x7f)
		if n == 126 {
			e := make([]byte, 2)
			if _, err := io.ReadFull(w.br, e); err != nil {
				return 0, nil, err
			}
			n = uint64(binary.BigEndian.Uint16(e))
		} else if n == 127 {
			e := make([]byte, 8)
			if _, err := io.ReadFull(w.br, e); err != nil {
				return 0, nil, err
			}
			n = binary.BigEndian.Uint64(e)
		}
		if n > 64<<20 {
			return 0, nil, errors.New("Nachricht zu gross")
		}
		var maske []byte
		if maskiert {
			maske = make([]byte, 4)
			if _, err := io.ReadFull(w.br, maske); err != nil {
				return 0, nil, err
			}
		}
		daten := make([]byte, n)
		if _, err := io.ReadFull(w.br, daten); err != nil {
			return 0, nil, err
		}
		if maskiert {
			for i := range daten {
				daten[i] ^= maske[i%4]
			}
		}
		switch op {
		case 9: // Ping
			_ = w.senden(10, daten)
			continue
		case 10: // Pong
			continue
		case 8: // Close
			return 8, daten, nil
		case 0: // Fortsetzung
			nachricht = append(nachricht, daten...)
		default:
			typ, nachricht = op, daten
		}
		if fin {
			return typ, nachricht, nil
		}
	}
}

func (w *wsConn) schliessen() { w.c.Close() }

// ---------------- Edge-Stimme ----------------

func edgeZeit() string {
	return time.Now().UTC().Format("Mon Jan 02 2006 15:04:05 GMT+0000 (Coordinated Universal Time)")
}

func stimmenName(kurzname string) string {
	t := strings.SplitN(kurzname, "-", 3)
	if len(t) != 3 {
		return kurzname
	}
	return fmt.Sprintf("Microsoft Server Speech Text to Speech Voice (%s-%s, %s)", t[0], t[1], t[2])
}

// Wort ist ein gesprochenes Wort mit Zeit (Sekunden) – für exakte Untertitel.
type Wort struct {
	Text  string
	Start float64
	Dauer float64
}

func edgeVersuch(text, stimme, tempo string) ([]byte, []Wort, int, string, error) {
	u := fmt.Sprintf("wss://speech.platform.bing.com/consumer/speech/synthesize/readaloud/edge/v1"+
		"?TrustedClientToken=%s&Sec-MS-GEC=%s&Sec-MS-GEC-Version=1-%s&ConnectionId=%s",
		edgeToken, secMsGec(), edgeVersion, zufallsHex(16))
	major := strings.SplitN(edgeVersion, ".", 2)[0]
	ws, resp, err := wsVerbinden(u, [][2]string{
		{"Pragma", "no-cache"},
		{"Cache-Control", "no-cache"},
		{"Origin", "chrome-extension://jdiccldimpdaibmpdkjnbmckianbfold"},
		{"User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" +
			major + ".0.0.0 Safari/537.36 Edg/" + major + ".0.0.0"},
		{"Accept-Language", "en-US,en;q=0.9"},
		{"Cookie", "muid=" + strings.ToUpper(zufallsHex(16)) + ";"},
	})
	if err != nil {
		if resp != nil {
			return nil, nil, resp.StatusCode, resp.Header.Get("Date"), err
		}
		return nil, nil, 0, "", err
	}
	defer ws.schliessen()

	konfig := "X-Timestamp:" + edgeZeit() + "\r\nContent-Type:application/json; charset=utf-8\r\nPath:speech.config\r\n\r\n" +
		`{"context":{"synthesis":{"audio":{"metadataoptions":{"sentenceBoundaryEnabled":"false","wordBoundaryEnabled":"true"},` +
		`"outputFormat":"audio-24khz-48kbitrate-mono-mp3"}}}}` + "\r\n"
	if err := ws.senden(1, []byte(konfig)); err != nil {
		return nil, nil, 0, "", err
	}

	var esc bytes.Buffer
	_ = xml.EscapeText(&esc, []byte(text))
	ssml := "<speak version='1.0' xmlns='http://www.w3.org/2001/10/synthesis' xml:lang='en-US'>" +
		"<voice name='" + stimmenName(stimme) + "'><prosody pitch='+0Hz' rate='" + tempo + "' volume='+0%'>" +
		esc.String() + "</prosody></voice></speak>"
	nachricht := "X-RequestId:" + zufallsHex(16) + "\r\nContent-Type:application/ssml+xml\r\nX-Timestamp:" + edgeZeit() +
		"Z\r\nPath:ssml\r\n\r\n" + ssml
	if err := ws.senden(1, []byte(nachricht)); err != nil {
		return nil, nil, 0, "", err
	}

	var audio []byte
	var woerter []Wort
	for {
		typ, daten, err := ws.lesen()
		if err != nil {
			return nil, nil, 0, "", err
		}
		switch typ {
		case 1:
			t := string(daten)
			if strings.Contains(t, "Path:audio.metadata") {
				if i := strings.Index(t, "\r\n\r\n"); i >= 0 {
					var m struct {
						Metadata []struct {
							Type string
							Data struct {
								Offset, Duration int64
								Text             struct{ Text string }
							}
						}
					}
					if json.Unmarshal([]byte(t[i+4:]), &m) == nil {
						for _, x := range m.Metadata {
							if x.Type == "WordBoundary" && strings.TrimSpace(x.Data.Text.Text) != "" {
								woerter = append(woerter, Wort{x.Data.Text.Text, float64(x.Data.Offset) / 1e7, float64(x.Data.Duration) / 1e7})
							}
						}
					}
				}
			}
			if strings.Contains(t, "Path:turn.end") {
				if len(audio) == 0 {
					return nil, nil, 0, "", errors.New("keine Audiodaten erhalten (Stimme richtig geschrieben?)")
				}
				return audio, woerter, 101, "", nil
			}
		case 2:
			if len(daten) < 2 {
				continue
			}
			hl := int(binary.BigEndian.Uint16(daten[:2]))
			if 2+hl > len(daten) {
				continue
			}
			if strings.Contains(string(daten[2:2+hl]), "Path:audio") {
				audio = append(audio, daten[2+hl:]...)
			}
		case 8:
			return nil, nil, 0, "", errors.New("Server hat die Verbindung geschlossen")
		}
	}
}

func edgeTTS(text, stimme, tempo, pfad string) ([]Wort, error) {
	for v := 0; v < 2; v++ {
		audio, woerter, status, datum, err := edgeVersuch(text, stimme, tempo)
		if err == nil {
			return woerter, os.WriteFile(pfad, audio, 0o644)
		}
		if status == 403 && datum != "" && v == 0 {
			if t, e := http.ParseTime(datum); e == nil {
				edgeSkew = t.Unix() - time.Now().Unix()
				continue
			}
		}
		return nil, err
	}
	return nil, errors.New("Edge-Stimme nicht erreichbar")
}

// ---------------- Windows-Stimme (Ersatz) ----------------

const sapiSkript = `param($aus, $txt, $sprache)
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$v = $s.GetInstalledVoices() | Where-Object { $_.Enabled -and $_.VoiceInfo.Culture.Name -like ($sprache + '*') } | Select-Object -First 1
if ($v) { $s.SelectVoice($v.VoiceInfo.Name) }
$s.SetOutputToWaveFile($aus)
$s.Speak([IO.File]::ReadAllText($txt, [Text.Encoding]::UTF8))
$s.Dispose()
`

func windowsTTS(text, stimme, pfad string) error {
	if runtime.GOOS != "windows" {
		return errors.New("nur unter Windows verfügbar")
	}
	tmp, err := os.MkdirTemp("", "kistudio")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ps1, txt := filepath.Join(tmp, "s.ps1"), filepath.Join(tmp, "t.txt")
	if err := os.WriteFile(ps1, []byte(sapiSkript), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(txt, []byte(text), 0o644); err != nil {
		return err
	}
	sprache := strings.SplitN(stimme, "-", 2)[0]
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ps1, pfad, txt, sprache)
	versteckeFenster(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Windows-Stimme: %v %s", err, kurz(string(out), 200))
	}
	if st, err := os.Stat(pfad); err != nil || st.Size() < 100 {
		return errors.New("Windows-Stimme hat keine Datei erzeugt")
	}
	return nil
}

// ---------------- Fish Audio ----------------

var fishIDMuster = regexp.MustCompile(`[0-9a-f]{32}`)

// fishID holt die Stimmen-ID aus einem Link wie https://fish.audio/m/<id> oder nimmt die ID direkt.
func fishID(s string) string {
	if m := fishIDMuster.FindString(strings.ToLower(s)); m != "" {
		return m
	}
	return strings.TrimSpace(s)
}

func fishBasis() string {
	if u := os.Getenv("KISTUDIO_FISH_URL"); u != "" {
		return u
	}
	return "https://api.fish.audio"
}

func fishBereit() bool { return fishKey != "" && strings.TrimSpace(cfg.FishStimme) != "" }

func fishTTS(text, pfad string) error {
	if fishKey == "" {
		return errors.New("kein Fish-Audio-Key")
	}
	if strings.TrimSpace(cfg.FishStimme) == "" {
		return errors.New("keine Fish-Stimme ausgewählt")
	}
	modelle := []string{cfg.FishModell}
	if cfg.FishModell != "s2.1-pro-free" {
		modelle = append(modelle, "s2.1-pro-free") // Gratis-Konten
	}
	var letzter error
	for _, m := range modelle {
		a, err := httpAnfrage("POST", fishBasis()+"/v1/tts",
			map[string]string{"Authorization": "Bearer " + fishKey, "model": m},
			map[string]any{"text": text, "reference_id": fishID(cfg.FishStimme), "format": "mp3", "mp3_bitrate": 128, "latency": "normal"},
			4*time.Minute)
		if err != nil {
			return err
		}
		if a.Status == 200 && len(a.Daten) > 500 {
			return os.WriteFile(pfad, a.Daten, 0o644)
		}
		switch a.Status {
		case 401:
			return errors.New("Fish Audio: Key ist ungültig")
		case 402:
			letzter = errors.New("Fish Audio: kein Guthaben mehr (Credits aufgebraucht)")
			continue
		case 429:
			return errors.New("Fish Audio: zu viele Anfragen – kurz warten")
		}
		letzter = fmt.Errorf("Fish Audio HTTP %d: %s", a.Status, kurz(string(a.Daten), 200))
		if a.Status != 400 && a.Status != 404 {
			break
		}
	}
	return letzter
}

func sprich(text, basis string, edgeKaputt *bool) (string, error) {
	p, _, _, err := sprichMit(text, basis, edgeKaputt)
	return p, err
}

// sprichMit erzeugt eine Audiodatei und gibt Pfad und benutzte Stimme zurück.
// Reihenfolge: Fish Audio (falls eingerichtet) -> Microsoft-Neuralstimme -> Windows-Stimme
func sprichMit(text, basis string, edgeKaputt *bool) (string, string, []Wort, error) {
	var fehler []string
	if cfg.StimmenAnbieter == "fish" || (cfg.StimmenAnbieter == "auto" && fishBereit()) {
		pfad := basis + ".mp3"
		err := fishTTS(text, pfad)
		if err == nil {
			return pfad, "Fish Audio (Stimme " + fishID(cfg.FishStimme) + ")", nil, nil
		}
		fehler = append(fehler, err.Error())
	}
	if !*edgeKaputt {
		pfad := basis + ".mp3"
		woerter, err := edgeTTS(text, cfg.Stimme, cfg.SprechTempo, pfad)
		if err == nil {
			return pfad, "Microsoft-Neuralstimme " + cfg.Stimme, woerter, nil
		}
		fehler = append(fehler, "Microsoft-Stimme: "+kurzerFehler(err))
		*edgeKaputt = true // für den Rest des Videos direkt die Ersatzstimme nehmen
	}
	pfad := basis + ".wav"
	if err := windowsTTS(text, cfg.Stimme, pfad); err == nil {
		return pfad, "Windows-Stimme", nil, nil
	} else {
		fehler = append(fehler, err.Error())
	}
	return "", "", nil, errors.New(strings.Join(fehler, " | "))
}

package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

var (
	iconCache   = map[int][]byte{}
	iconCacheMu sync.Mutex
)

// iconPNG zeichnet das App-Symbol: abgerundetes Quadrat mit Farbverlauf und einem Funkel-Stern.
func iconPNG(groesse int) []byte {
	iconCacheMu.Lock()
	defer iconCacheMu.Unlock()
	if b, ok := iconCache[groesse]; ok {
		return b
	}
	img := image.NewNRGBA(image.Rect(0, 0, groesse, groesse))
	s := float64(groesse)
	const sub = 4
	for py := 0; py < groesse; py++ {
		for px := 0; px < groesse; px++ {
			var r, g, b, a float64
			for sy := 0; sy < sub; sy++ {
				for sx := 0; sx < sub; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/sub) / s
					y := (float64(py) + (float64(sy)+0.5)/sub) / s
					// abgerundetes Quadrat
					dx := math.Max(math.Abs(x-0.5)-0.5+0.24, 0)
					dy := math.Max(math.Abs(y-0.5)-0.5+0.24, 0)
					if math.Hypot(dx, dy) > 0.24 {
						continue
					}
					// Verlauf: Lila oben links -> Orange unten rechts
					t := (x + y) / 2
					cr := 0.42*(1-t) + 0.98*t
					cg := 0.30*(1-t) + 0.52*t
					cb := 0.95*(1-t) + 0.32*t
					// Funkel-Stern (Astroide) + kleiner Stern
					sx1, sy1 := math.Abs(x-0.47)/0.30, math.Abs(y-0.53)/0.30
					sx2, sy2 := math.Abs(x-0.74)/0.10, math.Abs(y-0.27)/0.10
					if math.Sqrt(sx1)+math.Sqrt(sy1) < 1 || math.Sqrt(sx2)+math.Sqrt(sy2) < 1 {
						cr, cg, cb = 1, 1, 1
					}
					r, g, b, a = r+cr, g+cg, b+cb, a+1
				}
			}
			if a == 0 {
				continue
			}
			n := float64(sub * sub)
			img.SetNRGBA(px, py, color.NRGBA{uint8(r / a * 255), uint8(g / a * 255), uint8(b / a * 255), uint8(a / n * 255)})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	iconCache[groesse] = buf.Bytes()
	return buf.Bytes()
}

// iconICO baut eine .ico-Datei (mehrere Grössen, PNG-komprimiert) für Desktop-Symbol und Startmenü.
func iconICO() []byte {
	groessen := []int{256, 64, 48, 32, 16}
	var bilder [][]byte
	for _, g := range groessen {
		bilder = append(bilder, iconPNG(g))
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, []uint16{0, 1, uint16(len(groessen))})
	offset := 6 + 16*len(groessen)
	for i, g := range groessen {
		b := byte(g)
		if g >= 256 {
			b = 0
		}
		buf.Write([]byte{b, b, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&buf, binary.LittleEndian, []uint32{uint32(len(bilder[i])), uint32(offset)})
		offset += len(bilder[i])
	}
	for _, b := range bilder {
		buf.Write(b)
	}
	return buf.Bytes()
}

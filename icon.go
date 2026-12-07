package main

import (
	"bytes"
	"crypto/md5"
	"image/color"
	"image/png"
	"net/http"

	"github.com/fogleman/gg"
	"github.com/golang/freetype/truetype"
	"golang.org/x/image/font/gofont/goregular"
)

func isFiveDigits(s string) bool {
	if len(s) != 5 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func stopColor(stop string) color.RGBA {
	hash := md5.Sum([]byte(stop))
	return color.RGBA{R: hash[0], G: hash[1], B: hash[2], A: 255}
}

func handleIcon(w http.ResponseWriter, r *http.Request) {
	stop := r.URL.Query().Get("stop")
	if stop == "" {
		http.Error(w, "stop parameter missing", http.StatusBadRequest)
		return
	}

	if !isFiveDigits(stop) {
		http.Error(w, "not 5 digits", http.StatusBadRequest)
		return
	}

	bgColor := stopColor(stop)

	const S = 200
	maxWidth := float64(S) - 20
	dc := gg.NewContext(S, S)
	dc.SetColor(bgColor)
	dc.Clear()

	font, err := truetype.Parse(goregular.TTF)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	face := truetype.NewFace(font, &truetype.Options{Size: 48})
	dc.SetFontFace(face)

	// A dark outline preserves the white digits on pale stop colours.
	const outline = 2
	dc.SetRGB(0.12, 0.12, 0.12)
	for dy := -outline; dy <= outline; dy++ {
		for dx := -outline; dx <= outline; dx++ {
			if dx*dx+dy*dy <= outline*outline {
				dc.DrawStringWrapped(stop, S/2+float64(dx), S/2+float64(dy), 0.5, 0.5, maxWidth, 1.5, gg.AlignCenter)
			}
		}
	}
	dc.SetRGB(1, 1, 1)
	dc.DrawStringWrapped(stop, S/2, S/2, 0.5, 0.5, maxWidth, 1.5, gg.AlignCenter)

	var buf bytes.Buffer
	if err := png.Encode(&buf, dc.Image()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(buf.Bytes())
}

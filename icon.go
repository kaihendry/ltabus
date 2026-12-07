package main

import (
	"bytes"
	"crypto/md5"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var iconFont = sync.OnceValue(func() *opentype.Font {
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	return f
})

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

	const size = 200
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), image.NewUniform(stopColor(stop)), image.Point{}, draw.Src)

	face, err := opentype.NewFace(iconFont(), &opentype.FaceOptions{
		Size:    48,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() { _ = face.Close() }()

	d := &font.Drawer{Dst: img, Face: face}
	bounds, _ := d.BoundString(stop)
	x := fixed.I(size)/2 - (bounds.Min.X+bounds.Max.X)/2
	y := fixed.I(size)/2 - (bounds.Min.Y+bounds.Max.Y)/2

	// A dark outline preserves the white digits on pale stop colours.
	const outline = 2
	d.Src = image.NewUniform(color.RGBA{R: 31, G: 31, B: 31, A: 255})
	for dy := -outline; dy <= outline; dy++ {
		for dx := -outline; dx <= outline; dx++ {
			if dx*dx+dy*dy <= outline*outline {
				d.Dot = fixed.Point26_6{X: x + fixed.I(dx), Y: y + fixed.I(dy)}
				d.DrawString(stop)
			}
		}
	}
	d.Src = image.White
	d.Dot = fixed.Point26_6{X: x, Y: y}
	d.DrawString(stop)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(buf.Bytes())
}

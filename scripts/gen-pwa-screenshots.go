// Generate placeholder PWA screenshots. Replace with real captures from a
// running instance when a browser with system dependencies is available.
// Usage: go run scripts/gen-pwa-screenshots.go
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
)

func main() {
	dir := "web/static/screenshots"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}

	// Brand colours from app.css tokens.
	bg := color.RGBA{0x0b, 0x0d, 0x10, 0xff}
	surface := color.RGBA{0x14, 0x18, 0x1d, 0xff}
	accent := color.RGBA{0xff, 0x6b, 0x35, 0xff}
	text := color.RGBA{0xe8, 0xea, 0xed, 0xff}
	muted := color.RGBA{0x9a, 0xa0, 0xa6, 0xff}

	// Desktop: 1280x720 (wide form factor).
	drawScreenshot(dir+"/desktop.png", 1280, 720, bg, surface, accent, text, muted, "Niemandsland", "Trainer control for indoor cycling")

	// Mobile: 540x720 (narrow form factor).
	drawScreenshot(dir+"/mobile.png", 540, 720, bg, surface, accent, text, muted, "Niemandsland", "Trainer control")

	fmt.Println("generated desktop.png (1280x720) and mobile.png (540x720)")
}

func drawScreenshot(path string, w, h int, bg, surface, accent, text, muted color.RGBA, title, subtitle string) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	// Background.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, bg)
		}
	}

	// Centered card.
	cardW := w * 3 / 4
	cardH := h / 2
	cardX := (w - cardW) / 2
	cardY := (h - cardH) / 2
	for y := cardY; y < cardY+cardH; y++ {
		for x := cardX; x < cardX+cardW; x++ {
			img.Set(x, y, surface)
		}
	}

	// Accent bar at the top of the card.
	barH := 4
	for y := cardY; y < cardY+barH; y++ {
		for x := cardX; x < cardX+cardW; x++ {
			img.Set(x, y, accent)
		}
	}

	// Brand mark: a simple "N" shape in the accent colour, centred.
	markSize := cardH / 3
	markX := cardX + (cardW-markSize)/2
	markY := cardY + cardH/4
	drawBrandMark(img, markX, markY, markSize, accent)

	// Title bar (simulated text as a filled rectangle).
	titleW := cardW / 2
	titleH := 24
	titleX := cardX + (cardW-titleW)/2
	titleY := markY + markSize + 20
	for y := titleY; y < titleY+titleH; y++ {
		for x := titleX; x < titleX+titleW; x++ {
			img.Set(x, y, text)
		}
	}

	// Subtitle bar (simulated text, shorter and muted).
	subW := cardW / 3
	subH := 14
	subX := cardX + (cardW-subW)/2
	subY := titleY + titleH + 12
	for y := subY; y < subY+subH; y++ {
		for x := subX; x < subX+subW; x++ {
			img.Set(x, y, muted)
		}
	}

	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

// drawBrandMark draws the Niemandsland "N" brand mark: two vertical strokes
// connected by a diagonal, matching the favicon.svg path.
func drawBrandMark(img *image.RGBA, x, y, size int, c color.RGBA) {
	stroke := size / 8
	if stroke < 2 {
		stroke = 2
	}
	// Left vertical stroke.
	for dy := 0; dy < size; dy++ {
		for dx := 0; dx < stroke; dx++ {
			img.Set(x+dx, y+dy, c)
		}
	}
	// Right vertical stroke.
	for dy := 0; dy < size; dy++ {
		for dx := 0; dx < stroke; dx++ {
			img.Set(x+size-stroke+dx, y+dy, c)
		}
	}
	// Diagonal from top-left to bottom-right.
	for i := 0; i < size; i++ {
		for dx := 0; dx < stroke; dx++ {
			px := x + i
			py := y + i
			if px < x+size && py < y+size {
				img.Set(px+dx, py, c)
			}
		}
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // MAL sometimes serves PNG posters
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// HolyArrs 1.3.1 serves plugin page files with Cross-Origin-Resource-Policy:
// same-origin, and the page's sandboxed frame has an opaque origin, so the
// page cannot load images (or any file) by address. Posters are therefore
// shrunk here and written into the page as data: addresses.

const thumbW, thumbH = 96, 144

func (a *App) thumbPath(id int) string {
	return dataPath(a.cfg.DataDir, "thumbs", strconv.Itoa(id)+".jpg")
}

// rawPath is where a poster Go can't decode (MAL serves some as WebP) is
// kept as it came, already small.
func (a *App) rawPath(id int) string {
	return dataPath(a.cfg.DataDir, "thumbs", strconv.Itoa(id)+".raw")
}

func (a *App) haveThumb(id int) bool {
	for _, p := range []string{a.thumbPath(id), a.rawPath(id)} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// thumbURI is the kept thumbnail as a data: address, or "".
func (a *App) thumbURI(id int) string {
	if b, err := os.ReadFile(a.thumbPath(id)); err == nil && len(b) > 0 {
		return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
	}
	if b, err := os.ReadFile(a.rawPath(id)); err == nil && len(b) > 0 {
		if t := http.DetectContentType(b); strings.HasPrefix(t, "image/") {
			return "data:" + t + ";base64," + base64.StdEncoding.EncodeToString(b)
		}
	}
	return ""
}

// makeThumb fetches one poster and keeps a small copy.
func (a *App) makeThumb(ctx context.Context, id int, url string) error {
	raw, err := a.mal.Picture(ctx, url)
	if err != nil {
		return err
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Not JPEG or PNG: keep MAL's own (medium, a few tens of KB) when it
		// is an image a browser shows.
		if t := http.DetectContentType(raw); strings.HasPrefix(t, "image/") && len(raw) <= 120<<10 {
			if err := ensureDir(dataPath(a.cfg.DataDir, "thumbs")); err != nil {
				return err
			}
			return os.WriteFile(a.rawPath(id), raw, 0o600)
		}
		return err
	}
	out := shrink(src, thumbW, thumbH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 72}); err != nil {
		return err
	}
	if err := ensureDir(dataPath(a.cfg.DataDir, "thumbs")); err != nil {
		return err
	}
	return os.WriteFile(a.thumbPath(id), buf.Bytes(), 0o600)
}

// shrink scales src to cover w×h (cropping the overflow), averaging each
// output pixel over its source box.
func shrink(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if sw == 0 || sh == 0 {
		return dst
	}
	scale := float64(sw) / float64(w)
	if s := float64(sh) / float64(h); s < scale {
		scale = s
	}
	offX := (float64(sw) - scale*float64(w)) / 2
	offY := (float64(sh) - scale*float64(h)) / 2
	for y := 0; y < h; y++ {
		y0 := b.Min.Y + int(offY+float64(y)*scale)
		y1 := b.Min.Y + int(offY+float64(y+1)*scale)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0 := b.Min.X + int(offX+float64(x)*scale)
			x1 := b.Min.X + int(offX+float64(x+1)*scale)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, n uint64
			for yy := y0; yy < y1 && yy < b.Max.Y; yy++ {
				for xx := x0; xx < x1 && xx < b.Max.X; xx++ {
					cr, cg, cb, _ := src.At(xx, yy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			if n > 0 {
				dst.Set(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
			}
		}
	}
	return dst
}

// thumbLoop keeps a thumbnail for every entry the page may show, a few a
// second, so MAL's image host isn't hammered.
func (a *App) thumbLoop(ctx context.Context) {
	failed := map[int]time.Time{}
	for ctx.Err() == nil {
		want := map[int]string{}
		a.view(func(s *State) {
			for _, e := range s.Entries {
				want[e.MAL.ID] = e.MAL.Picture
			}
			for _, ps := range s.People {
				for _, e := range ps.Entries {
					want[e.MAL.ID] = e.MAL.Picture
				}
			}
		})
		a.previewMu.Lock()
		if a.preview != nil {
			for _, e := range a.preview.Entries {
				want[e.MAL.ID] = e.MAL.Picture
			}
		}
		a.previewMu.Unlock()
		made := 0
		for id, u := range want {
			if ctx.Err() != nil {
				return
			}
			if u == "" || time.Since(failed[id]) < 24*time.Hour {
				continue
			}
			if a.haveThumb(id) {
				continue
			}
			if err := a.makeThumb(ctx, id, u); err != nil {
				failed[id] = time.Now()
				log.Printf("poster %d: %v", id, err)
				continue
			}
			made++
			sleep(ctx, 250*time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.thumbWake:
		case <-time.After(5 * time.Minute):
		}
	}
}

func (a *App) wakeThumbs() {
	select {
	case a.thumbWake <- struct{}{}:
	default:
	}
}

package main

import (
	"bytes"
	"embed"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed badges
var badgeFS embed.FS

// quality is what a title's file is: the part badges are made from.
type quality struct {
	Resolution int      `json:"resolution,omitempty"` // lines: 2160, 1080...
	HDR        []string `json:"hdr,omitempty"`
	Audio      string   `json:"audio,omitempty"`
	Atmos      bool     `json:"atmos,omitempty"`
	// Scores, as HolyArrs knows them; nothing when it doesn't.
	IMDb       float64 `json:"-"`
	RT         *int    `json:"-"`
	Metacritic *int    `json:"-"`
	Letterboxd float64 `json:"-"` // out of 5
	TMDB       float64 `json:"-"` // out of 10
}

func (q quality) empty() bool {
	return q.Resolution == 0 && len(q.HDR) == 0 && q.Audio == "" && q.IMDb == 0 && q.RT == nil && q.Metacritic == nil && q.Letterboxd == 0 && q.TMDB == 0
}

// resolutionBadge names the picture for a file's resolution and HDR kind,
// the same set Postarr uses: 4k, 4khdr, 4kdv, 4kdvhdr, 4kplus, 4kdvhdrplus...
func resolutionBadge(q quality) string {
	var res string
	switch r := q.Resolution; {
	case r >= 2000:
		res = "4k"
	case r >= 1000:
		res = "1080p"
	case r >= 700:
		res = "720p"
	case r >= 560:
		res = "576p"
	case r > 0:
		res = "480p"
	}
	h := strings.ToUpper(strings.Join(q.HDR, " "))
	h = strings.NewReplacer("_", " ", "-", " ").Replace(h)
	dv := strings.Contains(h, "DV") || strings.Contains(h, "DOLBY") || strings.Contains(h, "DOVI")
	plus := strings.Contains(h, "+") || strings.Contains(h, "PLUS")
	hdr := strings.Contains(h, "HDR") || strings.Contains(h, "HLG") || strings.Contains(h, "PQ")
	var sf string
	switch {
	case dv && hdr && plus:
		sf = "dvhdrplus"
	case dv && hdr:
		sf = "dvhdr"
	case dv:
		sf = "dv"
	case plus:
		sf = "plus" // HDR10+
	case hdr:
		sf = "hdr"
	}
	if res+sf == "" {
		return ""
	}
	return "badges/resolution/" + res + sf + ".png"
}

// audioBadge names the picture for a file's sound.
func audioBadge(q quality) string {
	a := strings.ToLower(q.Audio)
	a = strings.NewReplacer("-", "", "_", "", " ", "", ".", "").Replace(a)
	atmos := q.Atmos || strings.Contains(a, "atmos")
	var f string
	switch {
	case strings.Contains(a, "truehd") && atmos:
		f = "truehd_atmos"
	case strings.Contains(a, "truehd"):
		f = "truehd"
	case (strings.Contains(a, "eac3") || strings.Contains(a, "ddp") || a == "dd+") && atmos:
		f = "plus_atmos"
	case atmos:
		f = "dolby_atmos"
	case strings.Contains(a, "eac3") || strings.Contains(a, "ddp") || a == "dd+":
		f = "plus"
	case a == "ac3" || a == "dd":
		f = "digital"
	case strings.Contains(a, "dtsx"):
		f = "dtsx"
	case strings.Contains(a, "dtses"):
		f = "dtses"
	case strings.Contains(a, "dts") && strings.Contains(a, "hra"):
		f = "hra"
	case strings.Contains(a, "dts") && (strings.Contains(a, "ma") || strings.Contains(a, "hd")):
		f = "ma"
	case strings.Contains(a, "dts"):
		f = "dts"
	case a == "aac", a == "flac", a == "mp3", a == "opus":
		f = a
	case a == "pcm" || a == "lpcm":
		f = "pcm"
	}
	if f == "" {
		return ""
	}
	return "badges/audio/" + f + ".png"
}

var (
	badgeMu    sync.Mutex
	badgeCache = map[string]image.Image{}
)

// badgeImage reads one badge picture, cut down to the part that is not see-through.
func badgeImage(name string) image.Image {
	badgeMu.Lock()
	defer badgeMu.Unlock()
	if im, ok := badgeCache[name]; ok {
		return im
	}
	var out image.Image
	if b, err := badgeFS.ReadFile(name); err == nil {
		if im, err := png.Decode(bytes.NewReader(b)); err == nil {
			out = trimSides(im)
		}
	}
	badgeCache[name] = out
	return out
}

// trimSides cuts the empty left and right margins off a badge, so every
// variant starts at the same edge whatever margin its file carries.
func trimSides(im image.Image) image.Image {
	b := im.Bounds()
	l, r := b.Max.X, b.Min.X-1
	for x := b.Min.X; x < b.Max.X; x++ {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if _, _, _, a := im.At(x, y).RGBA(); a > 0x1000 {
				if x < l {
					l = x
				}
				if x > r {
					r = x
				}
				break
			}
		}
	}
	if r < l {
		return im
	}
	type sub interface {
		SubImage(image.Rectangle) image.Image
	}
	if s, ok := im.(sub); ok {
		return s.SubImage(image.Rect(l, b.Min.Y, r+1, b.Max.Y))
	}
	return im
}

// The sizes follow Postarr's defaults: a badge box is 6.6% of the poster's
// height, black at 78%, with the picture inside it.
// maxBytes is the largest picture sent on. HolyArrs takes 8 MB, but the
// picture travels as text a third longer, and that whole message has its own limit.
const maxBytes = 5 << 20

// defaultOpacity is pillOpacity as a whole percentage.
const defaultOpacity = 78

const (
	boxHeight   = 0.066
	pillOpacity = 0.78
	maxSide     = 3000 // HolyArrs takes up to 4000; 2000x3000 is a full-size poster
	resInside   = 0.48 // how much of the box's height the resolution picture fills
	audioInside = 0.70
	fontSize    = 28   // pixels on a 1500-pixel-tall poster
	textGap     = 0.15 // space between a picture and its text, in box heights
	textTail    = 0.17 // and after the text
)

// placed is one badge ready to draw.
type placed struct {
	name   string
	im     image.Image
	text   string
	x, y   float64 // where its anchor sits, as a part of the poster
	inside float64 // the picture's height inside the box
}

// plan lists the badges a poster gets: the ones switched on that there is
// something to show for.
func plan(q quality, o layout) []placed {
	var todo []placed
	add := func(name string, c badgeCfg, file, text string, inside float64) {
		if !c.On || file == "" {
			return
		}
		if im := badgeImage(file); im != nil {
			todo = append(todo, placed{name, im, text, c.X, c.Y, inside})
		}
	}
	add("resolution", o.Resolution, resolutionBadge(q), "", resInside)
	add("audio", o.Audio, audioBadge(q), "", audioInside)
	if q.IMDb > 0 {
		add("imdb", o.IMDb, "badges/rating/IMDb.png", strconv.FormatFloat(q.IMDb, 'f', 1, 64), audioInside)
	}
	if q.RT != nil {
		f := "badges/rating/RT-Crit-Rotten.png"
		if *q.RT >= 60 {
			f = "badges/rating/RT-Crit-Fresh.png"
		}
		add("rt", o.RT, f, strconv.Itoa(*q.RT)+"%", audioInside)
	}
	if q.Metacritic != nil {
		add("metacritic", o.Metacritic, "badges/rating/Metacritic.png", strconv.Itoa(*q.Metacritic), audioInside)
	}
	if q.Letterboxd > 0 {
		add("letterboxd", o.Letterboxd, "badges/rating/Letterboxd.png", strconv.FormatFloat(q.Letterboxd, 'f', 1, 64), audioInside)
	}
	if q.TMDB > 0 {
		add("tmdb", o.TMDB, "badges/rating/TMDb.png", strconv.FormatFloat(q.TMDB, 'f', 1, 64), audioInside)
	}
	return todo
}

//go:embed fonts/Inter-Medium.ttf
var interTTF []byte

var (
	fontOnce sync.Once
	fontFile *opentype.Font
)

func textFace(px float64) font.Face {
	fontOnce.Do(func() { fontFile, _ = opentype.Parse(interTTF) })
	if fontFile == nil {
		return nil
	}
	f, err := opentype.NewFace(fontFile, &opentype.FaceOptions{Size: px, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	return f
}

// addBadges draws the badges for q on a poster and returns it as a JPEG.
// A poster that needs no badge comes back untouched.
func addBadges(pic []byte, q quality, o layout) ([]byte, error) {
	todo := plan(q, o)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(pic))
	if err != nil {
		return nil, errors.New("could not read the picture")
	}
	// With nothing to draw, a picture HolyArrs will take as it is goes through
	// untouched; one that is too big for it is still made smaller below.
	if len(todo) == 0 && cfg.Width <= 4000 && cfg.Height <= 4000 && cfg.Width*cfg.Height <= 16_000_000 && len(pic) <= maxBytes {
		return pic, nil
	}
	if cfg.Width*cfg.Height > 40_000_000 {
		return nil, errors.New("the picture is too large to add badges to")
	}
	src, _, err := image.Decode(bytes.NewReader(pic))
	if err != nil {
		return nil, errors.New("could not read the picture")
	}
	w, h := cfg.Width, cfg.Height
	if m := max(w, h); m > maxSide {
		w, h = w*maxSide/m, h*maxSide/m
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == cfg.Width && h == cfg.Height {
		draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	}

	// Text is sized from a 1500-pixel poster, as in Postarr, and the box
	// grows when the text needs it.
	fontPx := math.Max(float64(h)/1500*fontSize, 8)
	boxH := math.Max(math.Max(float64(h)*boxHeight, 14), fontPx*1.55)
	radius := math.Max(boxH*0.22, 4)
	padX := boxH * 0.18
	var face font.Face
	for _, p := range todo {
		ib := p.im.Bounds()
		ih := boxH * p.inside
		iw := float64(ib.Dx()) / float64(ib.Dy()) * ih
		var textW float64
		if p.text != "" {
			if face == nil {
				if face = textFace(fontPx); face == nil {
					return nil, errors.New("could not load the badge font")
				}
			}
			textW = float64(font.MeasureString(face, p.text)) / 64
		}
		boxW := iw + padX*2
		if p.text != "" {
			boxW += textW + boxH*textGap + boxH*textTail
		}
		cx, cy := p.x*float64(w), p.y*float64(h)
		// Left side keeps its left edge, right side its right edge, the middle stays centred.
		bx := cx
		switch {
		case p.x > 0.55:
			bx = cx - boxW
		case p.x >= 0.45:
			bx = cx - boxW/2
		}
		bx = math.Min(math.Max(bx, 0), math.Max(0, float64(w)-boxW))
		by := math.Min(math.Max(cy-boxH/2, 0), float64(h)-boxH)
		fillRound(dst, bx, by, boxW, boxH, radius, float64(o.opacity())/100)
		r := image.Rect(int(math.Round(bx+padX)), int(math.Round(by+(boxH-ih)/2)),
			int(math.Round(bx+padX+iw)), int(math.Round(by+(boxH+ih)/2)))
		draw.CatmullRom.Scale(dst, r, p.im, ib, draw.Over, nil)
		if p.text != "" {
			m := face.Metrics()
			// Sit the text's middle on the box's middle.
			base := by + boxH/2 + (float64(m.Ascent)-float64(m.Descent))/64/2
			d := font.Drawer{Dst: dst, Src: image.White, Face: face,
				Dot: fixed.Point26_6{X: fixed.Int26_6((bx + padX + iw + boxH*textGap) * 64), Y: fixed.Int26_6(base * 64)}}
			d.DrawString(p.text)
		}
	}
	var out bytes.Buffer
	// Kept under maxBytes: saved a little coarser each time until it fits.
	for _, quality := range []int{91, 85, 78, 70, 60} {
		out.Reset()
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality}); err != nil {
			return nil, errors.New("could not save the picture")
		}
		if out.Len() <= maxBytes {
			break
		}
	}
	return out.Bytes(), nil
}

// fillRound darkens a rounded box, with soft edges.
func fillRound(dst *image.RGBA, x, y, w, h, r, opacity float64) {
	b := dst.Bounds()
	for py := int(math.Floor(y)); py <= int(math.Ceil(y+h)); py++ {
		for px := int(math.Floor(x)); px <= int(math.Ceil(x+w)); px++ {
			if !(image.Point{px, py}.In(b)) {
				continue
			}
			// How far the pixel's middle is inside the rounded box.
			fx, fy := float64(px)+0.5, float64(py)+0.5
			dx := math.Max(math.Max(x+r-fx, fx-(x+w-r)), 0)
			dy := math.Max(math.Max(y+r-fy, fy-(y+h-r)), 0)
			var d float64
			if dx > 0 && dy > 0 {
				d = r - math.Hypot(dx, dy)
			} else {
				d = math.Min(math.Min(fx-x, x+w-fx), math.Min(fy-y, y+h-fy))
			}
			cover := math.Min(math.Max(d+0.5, 0), 1) * opacity
			if cover <= 0 {
				continue
			}
			c := dst.RGBAAt(px, py)
			k := 1 - cover
			dst.SetRGBA(px, py, color.RGBA{uint8(float64(c.R) * k), uint8(float64(c.G) * k), uint8(float64(c.B) * k), 255})
		}
	}
}

// hubBytes is the largest picture HolyArrs takes from a plugin in practice:
// its whole message, with the picture as text a third longer, stops at 1 MB.
const hubBytes = 700 << 10

// fitBytes makes a picture fit in limit bytes, first by saving it coarser
// and then by making it smaller, and leaves one that already fits alone.
func fitBytes(pic []byte, limit int) ([]byte, error) {
	if len(pic) <= limit {
		return pic, nil
	}
	src, _, err := image.Decode(bytes.NewReader(pic))
	if err != nil {
		return nil, errors.New("could not read the picture")
	}
	sb := src.Bounds()
	var out bytes.Buffer
	for _, scale := range []float64{1, 0.8, 0.65, 0.5, 0.4, 0.3} {
		im := src
		if scale < 1 {
			dst := image.NewRGBA(image.Rect(0, 0, int(float64(sb.Dx())*scale), int(float64(sb.Dy())*scale)))
			draw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, draw.Src, nil)
			im = dst
		}
		for _, quality := range []int{86, 76} {
			out.Reset()
			if err := jpeg.Encode(&out, im, &jpeg.Options{Quality: quality}); err != nil {
				return nil, errors.New("could not save the picture")
			}
			if out.Len() <= limit {
				return out.Bytes(), nil
			}
		}
	}
	return nil, errors.New("the picture could not be made small enough for HolyArrs")
}

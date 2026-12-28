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
	"time"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed badges
var badgeFS embed.FS

// quality is what a title's file is: the part badges are made from.
type quality struct {
	// The picture names in the title's details as HolyArrs gave them, read
	// along with the rest; hubRead says the details could be read at all.
	hubArt  []string
	hubRead bool
	// unsure names who didn't answer when asked about the title, "" when all
	// did. Badges may then be missing here that the title should have.
	unsure string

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
	Audience   *int    `json:"-"` // Rotten Tomatoes audience, out of 100
	Trakt      *int    `json:"-"` // out of 100
	// What else is known about the title and its file.
	Rating     string    `json:"-"` // content rating: PG-13, TV-MA...
	Edition    string    `json:"-"` // the picture's name: extended, directors...
	Language   string    `json:"-"` // original language, two letters
	Source     string    `json:"-"` // BluRay, WEB-DL...
	Status     string    `json:"-"` // a show's: running, ended...
	Runtime    int       `json:"-"` // minutes, movies only
	Versions   int       `json:"-"` // files a movie has
	AudioLangs int       `json:"-"`
	SubLangs   int       `json:"-"`
	Episodes   int       `json:"-"` // episodes with a file
	Added      time.Time `json:"-"` // when the newest file arrived
	// From TMDB and OMDb.
	Streaming, Network, Studio  string `json:"-"`
	Trending, Popular           bool   `json:"-"`
	OscarWin, OscarNom, EmmyWin bool   `json:"-"`
	Top250                      bool   `json:"-"` // in the IMDb Top 250
	demo                        bool   // the badge page's sample: show every badge at once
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
	tag    string // what the badge shows, when its text does not say: the picture's name
	name   string
	im     image.Image
	text   string
	x, y   float64 // where its anchor sits, as a part of the poster
	inside float64 // the picture's height inside the box
	ribbon bool    // a bare corner sash, sized by the poster's width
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
			todo = append(todo, placed{"", name, im, text, c.X, c.Y, inside, false})
		}
	}
	// more is for the badges added after the first seven: a picture when
	// there is one for it, otherwise words alone.
	more := func(name string, c badgeCfg, file, text string) {
		if !c.On || (file == "" && text == "") {
			return
		}
		var im image.Image
		if file != "" {
			im = badgeImage(file)
		}
		if im == nil && text == "" {
			return
		}
		todo = append(todo, placed{file, name, im, text, c.X, c.Y, audioInside, false})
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
	if q.Audience != nil {
		f := "badges/rating/RT-Aud-Rotten.png"
		if *q.Audience >= 60 {
			f = "badges/rating/RT-Aud-Fresh.png"
		}
		more("audience", o.Audience, f, strconv.Itoa(*q.Audience)+"%")
	}
	if q.Trakt != nil {
		more("trakt", o.Trakt, "badges/rating/Trakt.png", strconv.Itoa(*q.Trakt)+"%")
	}
	if q.Rating != "" {
		if f := ratingBadge(q.Rating); f != "" {
			more("content_rating", o.ContentRating, f, "")
		} else {
			more("content_rating", o.ContentRating, "", q.Rating)
		}
	}
	if q.Edition != "" {
		more("edition", o.Edition, "badges/edition/"+q.Edition+".png", "")
	}
	if q.Language != "" {
		if c := flagOf[q.Language]; c != "" {
			more("language", o.Language, "badges/flag/"+c+".png", "")
		} else {
			more("language", o.Language, "", strings.ToUpper(q.Language))
		}
	}
	more("source", o.Source, "", q.Source)
	if q.Runtime > 0 {
		t := strconv.Itoa(q.Runtime) + "m"
		if q.Runtime >= 60 {
			t = strconv.Itoa(q.Runtime/60) + "h " + strconv.Itoa(q.Runtime%60) + "m"
		}
		more("runtime", o.Runtime, "", t)
	}
	if q.Versions >= 2 {
		more("versions", o.Versions, "badges/misc/versions.png", "")
	}
	if q.AudioLangs >= 3 {
		more("audio_langs", o.AudioLangs, "badges/misc/multi_audio.png", "")
	} else if q.AudioLangs == 2 {
		more("audio_langs", o.AudioLangs, "badges/misc/dual_audio.png", "")
	}
	if q.SubLangs >= 3 {
		more("sub_langs", o.SubLangs, "badges/misc/multi_subs.png", "")
	} else if q.SubLangs == 2 {
		more("sub_langs", o.SubLangs, "badges/misc/dual_subs.png", "")
	}
	switch s := strings.ToLower(q.Status); {
	case strings.Contains(s, "running") || strings.Contains(s, "return"):
		more("status", o.Status, "", "Returning")
	case strings.Contains(s, "ended"):
		more("status", o.Status, "", "Ended")
	case strings.Contains(s, "cancel"):
		more("status", o.Status, "", "Cancelled")
	}
	if q.Episodes > 0 {
		more("episodes", o.Episodes, "", strconv.Itoa(q.Episodes)+" Episodes")
	}
	if !q.Added.IsZero() && time.Since(q.Added) < newDays*24*time.Hour {
		more("new", o.New, "", "NEW")
	}
	if f := hdrBadge(q); f != "" {
		more("hdr", o.HDR, f, "")
	}
	// A logo when there is one, otherwise the name in words.
	logo := func(name string, c badgeCfg, folder, who string) {
		if who == "" {
			return
		}
		if f := findLogo(folder, who); f != "" {
			more(name, c, f, "")
		} else {
			more(name, c, "", who)
		}
	}
	logo("streaming", o.Streaming, "streaming", q.Streaming)
	// A streaming original has the same network and service: one logo is enough.
	if !(o.Streaming.On && q.Streaming != "" && brandKey(q.Streaming) == brandKey(q.Network)) || q.demo {
		logo("network", o.Network, "network", q.Network)
	}
	logo("studio", o.Studio, "studio", q.Studio)
	if q.Trending {
		more("trending", o.Trending, "", "Trending")
	}
	if q.Popular {
		more("popular", o.Popular, "", "Popular")
	}
	// Awards are corner ribbons; only one sits in any one corner.
	ribbon := func(name string, c badgeCfg, file string) {
		if !c.On {
			return
		}
		for _, p := range todo {
			if p.ribbon && !q.demo && math.Abs(p.x-c.X) < 0.12 && math.Abs(p.y-c.Y) < 0.12 {
				return
			}
		}
		if im := badgeImage(file); im != nil {
			todo = append(todo, placed{file, name, im, "", c.X, c.Y, 1, true})
		}
	}
	if q.OscarWin {
		ribbon("oscar_winner", o.OscarWin, "badges/ribbon/oscars.png")
	}
	if q.OscarNom && (q.demo || !(q.OscarWin && o.OscarWin.On)) {
		more("oscar_nominee", o.OscarNom, "", "Oscar Nominee")
	}
	if q.EmmyWin {
		ribbon("emmy_winner", o.Emmy, "badges/ribbon/emmys.png")
	}
	// After the awards, so an Oscar winner in the same corner keeps its Oscar ribbon.
	if q.Top250 {
		ribbon("imdb_top250", o.Top250, "badges/ribbon/imdb.png")
	}
	return todo
}

// ribbonWidth is a corner ribbon's width as a part of the poster's, as in Postarr.
const ribbonWidth = 0.22

// hdrBadge names the picture for the HDR kind alone.
func hdrBadge(q quality) string {
	f := resolutionBadge(quality{HDR: q.HDR})
	if f == "" {
		return ""
	}
	return f
}

// newDays is how long a title wears the NEW badge, as in Postarr.
const newDays = 14

// ratingBadge names the picture for a content rating, or "" when there is none.
func ratingBadge(r string) string {
	k := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(r)), " ", "")
	k = strings.TrimPrefix(k, "us/")
	f := map[string]string{"g": "usg", "pg": "uspg", "pg-13": "uspg-13", "pg13": "uspg-13", "r": "usr", "nc-17": "usnc-17", "nc17": "usnc-17",
		"nr": "usnr", "unrated": "usnr", "notrated": "usnr", "tv-y": "ustv-y", "tvy": "ustv-y", "tv-y7": "ustv-y", "tvy7": "ustv-y",
		"tv-g": "ustv-g", "tvg": "ustv-g", "tv-pg": "ustv-pg", "tvpg": "ustv-pg", "tv-14": "ustv-14", "tv14": "ustv-14", "tv-ma": "ustv-ma", "tvma": "ustv-ma"}[k]
	if f == "" {
		return ""
	}
	return "badges/cr/" + f + ".png"
}

// flagOf gives the flag picture for a language: the country it is most tied to.
var flagOf = map[string]string{"en": "us", "ja": "jp", "ko": "kr", "zh": "cn", "hi": "in", "sv": "se", "da": "dk", "fr": "fr", "de": "de",
	"es": "es", "it": "it", "pt": "pt", "ru": "ru", "nl": "nl", "pl": "pl", "tr": "tr", "no": "no", "fi": "fi", "el": "gr", "he": "il",
	"ar": "sa", "th": "th", "cs": "cz", "hu": "hu", "id": "id", "uk": "ua", "vi": "vn", "ro": "ro", "fa": "ir", "ta": "in", "te": "in"}

// editionOf finds an edition in a file or release name and gives the name
// of its picture, or "".
func editionOf(name string) string {
	n := strings.ToLower(strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(name))
	for _, e := range [][2]string{{"director", "directors"}, {"extended", "extended"}, {"unrated", "unrated"}, {"uncut", "uncut"},
		{"theatrical", "theatrical"}, {"imax", "imax"}, {"ultimate", "ultimate"}, {"criterion", "criterion"}, {"collector", "collector"},
		{"remaster", "remastered"}, {"definitive", "definitive"}, {"special edition", "special"}, {"anniversary", "anniversary"},
		{"alternate", "alternate"}, {"final cut", "final"}, {"open matte", "openmatte"}} {
		if strings.Contains(n, e[0]) {
			return e[1]
		}
	}
	return ""
}

// sourceOf turns HolyArrs' word for where a file came from into a label.
func sourceOf(s string) string {
	s = strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(s))
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "remux"):
		return "Remux"
	case strings.Contains(s, "bluray") || strings.Contains(s, "bdrip") || strings.Contains(s, "brrip"):
		return "BluRay"
	case strings.Contains(s, "webdl"):
		return "WEB-DL"
	case strings.Contains(s, "webrip"):
		return "WEBRip"
	case strings.Contains(s, "web"):
		return "WEB"
	case strings.Contains(s, "hdtv") || s == "tv":
		return "HDTV"
	case strings.Contains(s, "dvd"):
		return "DVD"
	}
	return strings.ToUpper(s)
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

// posterShape is the part of a picture that a poster tile shows: the middle
// of it, two wide for every three tall. HolyArrs and Plex both show posters
// in a tile that shape and trim what sticks out, so a badge has to be placed
// on what is left or it sits nearer the edge on a wide poster (1000x1426)
// than on a true one (1000x1500). A picture within a pixel of 2:3 is left whole.
func posterShape(b image.Rectangle) image.Rectangle {
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return b
	}
	if tw := int(math.Round(float64(h) * 2 / 3)); w-tw > 1 { // too wide: trim the sides
		x := b.Min.X + (w-tw)/2
		return image.Rect(x, b.Min.Y, x+tw, b.Max.Y)
	}
	if th := int(math.Round(float64(w) * 3 / 2)); h-th > 1 { // too tall: trim top and bottom
		y := b.Min.Y + (h-th)/2
		return image.Rect(b.Min.X, y, b.Max.X, y+th)
	}
	return b
}

// addBadges draws the badges for q on a picture and returns it as a JPEG.
// A picture that needs no badge comes back untouched. With poster set, a
// picture that gets badges is first trimmed to a poster's shape, so the
// badges sit the same distance from the edges on every title.
func addBadges(pic []byte, q quality, o layout, poster bool) ([]byte, error) {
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
	// from is the part of the picture that is kept.
	from := src.Bounds()
	if poster && len(todo) > 0 {
		from = posterShape(from)
	}
	w, h := from.Dx(), from.Dy()
	if m := max(w, h); m > maxSide {
		w, h = w*maxSide/m, h*maxSide/m
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == from.Dx() && h == from.Dy() {
		draw.Draw(dst, dst.Bounds(), src, from.Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, from, draw.Src, nil)
	}

	// Text is sized from a 1500-pixel poster, as in Postarr, and the box
	// grows when the text needs it.
	scale := float64(o.size()) / 100
	fontPx := math.Max(float64(h)/1500*fontSize*scale, 8)
	boxH := math.Max(math.Max(float64(h)*boxHeight*scale, 14), fontPx*1.55)
	radius := math.Max(boxH*0.22, 4)
	padX := boxH * 0.18
	var face font.Face
	for _, p := range todo {
		if p.ribbon {
			rb := p.im.Bounds()
			rw := float64(w) * ribbonWidth * scale
			rh := float64(rb.Dy()) / float64(rb.Dx()) * rw
			rx := math.Min(math.Max(p.x*float64(w)-rw/2, 0), math.Max(0, float64(w)-rw))
			ry := math.Min(math.Max(p.y*float64(h)-rh/2, 0), math.Max(0, float64(h)-rh))
			r := image.Rect(int(math.Round(rx)), int(math.Round(ry)), int(math.Round(rx+rw)), int(math.Round(ry+rh)))
			draw.CatmullRom.Scale(dst, r, p.im, rb, draw.Over, nil)
			continue
		}
		var ib image.Rectangle
		ih := boxH * p.inside
		iw := 0.0
		if p.im != nil {
			ib = p.im.Bounds()
			iw = float64(ib.Dx()) / float64(ib.Dy()) * ih
		}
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
		gap := boxH * textGap
		switch {
		case p.im == nil: // words alone: the same space either side
			gap = 0
			boxW = textW + padX*3
		case p.text != "":
			boxW += textW + gap + boxH*textTail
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
		if p.im != nil {
			draw.CatmullRom.Scale(dst, r, p.im, ib, draw.Over, nil)
		}
		textX := bx + padX + iw + gap
		if p.im == nil {
			textX = bx + padX*1.5
		}
		if p.text != "" {
			m := face.Metrics()
			// Sit the text's middle on the box's middle.
			base := by + boxH/2 + (float64(m.Ascent)-float64(m.Descent))/64/2
			d := font.Drawer{Dst: dst, Src: image.White, Face: face,
				Dot: fixed.Point26_6{X: fixed.Int26_6(textX * 64), Y: fixed.Int26_6(base * 64)}}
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

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTitlesShapes(t *testing.T) {
	for _, raw := range []string{
		`[{"id":3,"kind":"movie","name":"Heat","year":1995,"ids":{"tmdb":949}}]`,
		`{"titles":[{"id":3,"kind":"movie","name":"Heat","year":1995,"ids":{"tmdb":"949"}}]}`,
	} {
		var rows []map[string]any
		if json.Unmarshal([]byte(raw), &rows) != nil {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(raw), &obj); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal(obj["titles"], &rows)
		}
		if len(rows) != 1 || tmdbOf(rows[0]) != 949 || num(rows[0]["id"]) != 3 {
			t.Fatalf("bad read of %s", raw)
		}
	}
}

func TestPages(t *testing.T) {
	a := &app{tmdb: newTMDB("", ""), jobs: map[string]*applyJob{}, st: openStore(""), ctx: context.Background(), pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex("", ""), more: newExtra("", "")}
	for _, p := range []string{"app.css", "rpc/x.js", "../index.html", "apply~1~poster~..%2Fx.jpg.html", "index.htm"} {
		pl, _ := json.Marshal(map[string]string{"path": p})
		if _, err := a.pageFile(context.Background(), job{Op: "file", Payload: pl}); err == nil {
			t.Fatalf("%q was served", p)
		}
	}
	// A bad request shows the list with a message, and never reaches the network.
	for _, p := range []string{"pick~1.html", "apply~1~poster~bad.html", "wait~9~1.html"} {
		pl, _ := json.Marshal(map[string]string{"path": p})
		b, err := a.pageFile(context.Background(), job{Op: "file", Payload: pl})
		if err != nil || !strings.Contains(string(b), `"error"`) {
			t.Fatalf("%q: %v", p, err)
		}
	}
	out := string(render(map[string]any{"view": "list", "titles": []title{{ID: 1, Name: "</script><b>"}}}))
	if strings.Contains(out, "</script><b>") || strings.Contains(out, "/*DATA*/") || strings.Contains(out, "/*JS*/") || strings.Contains(out, "/*CSS*/") {
		t.Fatal("the page was not put together safely")
	}
	if !strings.Contains(out, "window.DATA=") || !strings.Contains(out, "color-scheme") {
		t.Fatal("the page is missing its parts")
	}
}

func TestBadges(t *testing.T) {
	if got := resolutionBadge(quality{Resolution: 2160, HDR: []string{"DV", "HDR10"}}); got != "badges/resolution/4kdvhdr.png" {
		t.Fatal(got)
	}
	if got := resolutionBadge(quality{Resolution: 1080}); got != "badges/resolution/1080p.png" {
		t.Fatal(got)
	}
	if got := audioBadge(quality{Audio: "dts_hd_ma"}); got != "badges/audio/ma.png" {
		t.Fatal(got)
	}
	if got := audioBadge(quality{Audio: "eac3", Atmos: true}); got != "badges/audio/plus_atmos.png" {
		t.Fatal(got)
	}
	// Every name the two functions can give has a picture behind it.
	for _, r := range []int{2160, 1080, 720, 576, 480} {
		for _, h := range [][]string{nil, {"HDR10"}, {"DV"}, {"DV", "HDR10"}, {"HDR10+"}, {"DV", "HDR10+"}} {
			if n := resolutionBadge(quality{Resolution: r, HDR: h}); badgeImage(n) == nil {
				t.Fatalf("no picture for %s", n)
			}
		}
	}
	for _, a := range []string{"mp3", "aac", "opus", "ac3", "dts", "eac3", "dts_es", "dts_hd_hra", "flac", "lpcm", "dts_hd_ma", "truehd", "dts_x"} {
		if n := audioBadge(quality{Audio: a}); badgeImage(n) == nil {
			t.Fatalf("no picture for %q (%s)", a, n)
		}
	}

	// A plain poster in, a poster with badges out.
	src := image.NewRGBA(image.Rect(0, 0, 1000, 1500))
	for i := range src.Pix {
		src.Pix[i] = uint8(90 + i%3*40)
	}
	var in bytes.Buffer
	_ = jpeg.Encode(&in, src, nil)
	l := defaultLayout()
	l.Audio.On, l.IMDb.On, l.RT.On, l.Metacritic.On, l.Letterboxd.On, l.TMDB.On = true, true, true, true, true, true
	out, err := addBadges(in.Bytes(), sampleQuality, l, true)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != 1000 || cfg.Height != 1500 || bytes.Equal(out, in.Bytes()) {
		t.Fatalf("bad result: %v %v", cfg, err)
	}
	if p := os.Getenv("POSTARR_TEST_OUT"); p != "" {
		_ = os.WriteFile(p, out, 0o644)
	}
	// No file, no badge: the picture is left alone.
	same, _ := addBadges(in.Bytes(), quality{}, l, true)
	if !bytes.Equal(same, in.Bytes()) {
		t.Fatal("a poster with no known quality was changed")
	}
}

func TestQualityRead(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`{"slots":[{"file":{"Quality":{"resolution":1080,"audio":"ac3"}}},
		{"file":{"quality":{"resolution":2160,"hdr":["DV"],"audio":"truehd"},"media_info":{"audio":[{"title":"TrueHD Atmos 7.1"}]}}}]}`), &v)
	var found []quality
	collect(v, &found)
	q := pick(found, true)
	if len(found) != 2 || q.Resolution != 2160 || !q.Atmos || audioBadge(q) != "badges/audio/truehd_atmos.png" {
		t.Fatalf("%+v from %+v", q, found)
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	st := openStore(dir)
	l := st.layout()
	l.Audio = badgeCfg{On: true, X: 7, Y: -1}
	st.setLayout(l)
	st.choose(12, "poster", "abc123.jpg", false, "s1", "")
	again := openStore(dir)
	if g := again.layout().Audio; !g.On || g.X != 1 || g.Y != 0 {
		t.Fatalf("%+v", g)
	}
	if again.chosen(12).Poster != "abc123.jpg" {
		t.Fatal("the choice was not kept")
	}
}

func TestOversized(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3000, 4500))
	var in bytes.Buffer
	_ = jpeg.Encode(&in, src, nil)
	out, err := addBadges(in.Bytes(), quality{}, defaultLayout(), true)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(out))
	if cfg.Width != 2000 || cfg.Height != 3000 {
		t.Fatalf("an oversized picture came back %dx%d", cfg.Width, cfg.Height)
	}
}

// Posters come in more than one shape, and a poster tile trims what does not
// fit 2:3. Badges go on after the trimming, so they sit the same distance
// from the edges whatever shape the poster came in.
func TestPosterShape(t *testing.T) {
	for _, c := range []struct{ w, h, wantW, wantH int }{
		{1000, 1500, 1000, 1500}, // a true poster
		{2000, 3001, 2000, 3001}, // within a pixel: left whole
		{1000, 1426, 951, 1426},  // TMDB's other size: the sides go
		{680, 1000, 667, 1000},   // TheTVDB's
		{1000, 1600, 1000, 1500}, // too tall: top and bottom go
	} {
		got := posterShape(image.Rect(0, 0, c.w, c.h))
		if got.Dx() != c.wantW || got.Dy() != c.wantH {
			t.Fatalf("%dx%d became %dx%d", c.w, c.h, got.Dx(), got.Dy())
		}
		// What is trimmed comes off both sides alike.
		if l, r := got.Min.X, c.w-got.Max.X; l-r > 1 || r-l > 1 {
			t.Fatalf("%dx%d lost %d on the left and %d on the right", c.w, c.h, l, r)
		}
		if top, bot := got.Min.Y, c.h-got.Max.Y; top-bot > 1 || bot-top > 1 {
			t.Fatalf("%dx%d lost %d at the top and %d at the bottom", c.w, c.h, top, bot)
		}
	}

	lay := defaultLayout()
	lay.Resolution = badgeCfg{On: true, X: 0.0512, Y: 0.0521}
	q := quality{Resolution: 1080}
	white := func(w, h int) []byte {
		im := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range im.Pix {
			im.Pix[i] = 255
		}
		var b bytes.Buffer
		_ = jpeg.Encode(&b, im, &jpeg.Options{Quality: 95})
		return b.Bytes()
	}
	// edge is how far in the badge's dark box starts, as a part of the width.
	edge := func(pic []byte) (w, h int, at float64) {
		im, _, err := image.Decode(bytes.NewReader(pic))
		if err != nil {
			t.Fatal(err)
		}
		b := im.Bounds()
		y := int(0.0521 * float64(b.Dy()))
		for x := 0; x < b.Dx(); x++ {
			if r, _, _, _ := im.At(x, y).RGBA(); r>>8 < 128 {
				return b.Dx(), b.Dy(), float64(x) / float64(b.Dx())
			}
		}
		t.Fatalf("no badge found on a %dx%d poster", b.Dx(), b.Dy())
		return
	}
	var first float64
	for i, size := range [][2]int{{600, 900}, {1000, 1426}, {680, 1000}, {1000, 1600}, {2000, 3000}} {
		out, err := addBadges(white(size[0], size[1]), q, lay, true)
		if err != nil {
			t.Fatal(err)
		}
		w, h, at := edge(out)
		if d := w*3 - h*2; d > 3 || d < -3 {
			t.Fatalf("a %dx%d poster came back %dx%d, not 2:3", size[0], size[1], w, h)
		}
		if i == 0 {
			first = at
		} else if d := at - first; d > 0.004 || d < -0.004 {
			t.Fatalf("the badge starts %.4f in on a %dx%d poster and %.4f in on a 600x900 one", at, size[0], size[1], first)
		}
		if p := os.Getenv("POSTARR_TEST_SHAPES"); p != "" {
			_ = os.WriteFile(p+"-"+strconv.Itoa(size[0])+"x"+strconv.Itoa(size[1])+".jpg", out, 0o644)
		}
	}
	if d := first - 0.0512; d > 0.004 || d < -0.004 {
		t.Fatalf("the badge starts %.4f in, not 0.0512", first)
	}

	// A background keeps its shape, badges or not, and so does a poster with
	// no badges to draw.
	wide, err := addBadges(white(1920, 1080), q, lay, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _, _ := image.DecodeConfig(bytes.NewReader(wide)); cfg.Width != 1920 || cfg.Height != 1080 {
		t.Fatalf("a background came back %dx%d", cfg.Width, cfg.Height)
	}
	in := white(1000, 1426)
	if same, _ := addBadges(in, quality{}, lay, true); !bytes.Equal(same, in) {
		t.Fatal("a poster with no badges was changed")
	}
}

func TestSignature(t *testing.T) {
	l := defaultLayout()
	q := quality{Resolution: 1080}
	a := signature("x.jpg", q, l)
	if a != signature("x.jpg", q, l) {
		t.Fatal("the same poster gave two signatures")
	}
	q4 := quality{Resolution: 2160}
	l2 := l
	l2.Resolution.X = 0.5
	for _, b := range []string{signature("y.jpg", q, l), signature("x.jpg", q4, l), signature("x.jpg", q, l2)} {
		if a == b {
			t.Fatal("a change went unnoticed")
		}
	}
	// A badge that is off, or a score nobody shows, changes nothing.
	q.IMDb = 7
	if a != signature("x.jpg", q, l) {
		t.Fatal("a hidden score changed the signature")
	}
}

func TestPlexItem(t *testing.T) {
	var l plexList
	raw := `{"MediaContainer":{"Metadata":[
		{"ratingKey":"7","type":"movie","guid":"plex://movie/abc","Guid":[{"id":"tmdb://603"}]},
		{"ratingKey":"8","type":"season","index":2,"guid":"com.plexapp.agents.imdb://tt0133093?lang=en"}]}}`
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	m := l.MediaContainer.Metadata
	if len(m) != 2 || m[0].RatingKey != "7" || len(m[0].IDs) != 1 || m[0].IDs[0] != "tmdb://603" {
		t.Fatalf("first: %+v", m)
	}
	if m[1].Index == nil || *m[1].Index != 2 || len(m[1].IDs) != 1 || m[1].IDs[0] != "imdb://tt0133093" {
		t.Fatalf("second: %+v", m[1])
	}
}

func TestPlex(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "tok" || strings.Contains(r.URL.RawQuery, "tok") {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			got = append(got, r.URL.Path+" "+r.Header.Get("Content-Type")+" "+strconv.Itoa(len(b)))
		case r.Method == "PUT":
			got = append(got, "PUT "+r.URL.Path+"?"+r.URL.RawQuery)
		case r.URL.Path == "/library/sections":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"},{"key":"3","type":"artist"}]}}`))
		case r.URL.Path == "/library/sections/1/all":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"imdb://tt1"},{"id":"tmdb://603"}]}]}}`))
		case r.URL.Path == "/library/sections/2/all":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"20","type":"show","Guid":[{"id":"tmdb://603"}]}]}}`))
		case r.URL.Path == "/library/metadata/20/children":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"21","type":"season","index":1},{"ratingKey":"22","type":"season","index":0}]}}`))
		// An item's details: Plex writes the library's number bare for one and in quotes for the other.
		case r.Method == "GET" && r.URL.Path == "/library/metadata/10":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","librarySectionID":1,"thumb":"/library/metadata/10/thumb/111","art":"/library/metadata/10/art/112"}]}}`))
		case r.Method == "GET" && r.URL.Path == "/library/metadata/21":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"21","type":"season","librarySectionID":"2","thumb":"/library/metadata/21/thumb/211","art":"/library/metadata/21/art/212"}]}}`))
		case r.URL.Path == "/library/metadata/10/posters":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"metadata://posters/a","selected":false},{"ratingKey":"upload://posters/b","selected":true}]}}`))
		case r.URL.Path == "/library/metadata/21/posters":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"https://image.tmdb.org/t/p/original/x.jpg","selected":"1"},{"ratingKey":"upload://posters/c","selected":"0"}]}}`))
		case r.URL.Path == "/photo/:/transcode":
			if r.URL.Query().Get("width") != "1000" || r.URL.Query().Get("height") != "1500" || r.URL.Query().Get("format") != "jpeg" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte("resized " + r.URL.Query().Get("url")))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	// The test server lives at a numbered address, which the real thing refuses.
	if newPlex(srv.URL, "tok").load(ctx, true) == nil {
		t.Fatal("a numbered Plex address should be refused")
	}
	p := newPlex(srv.URL+"/", " tok ")
	p.bad = ""
	// The same TMDB number is a movie and a show: each finds its own.
	if k, err := p.find(ctx, title{Kind: "movie", TMDB: 603}); err != nil || k != "10" {
		t.Fatalf("movie: %q %v", k, err)
	}
	if k, _ := p.find(ctx, title{Kind: "show", TMDB: 603}); k != "20" {
		t.Fatalf("show: %q", k)
	}
	if k, _ := p.find(ctx, title{Kind: "movie", IMDb: "tt1"}); k != "10" {
		t.Fatalf("by imdb: %q", k)
	}
	if k, _ := p.find(ctx, title{Kind: "movie", TMDB: 9}); k != "" {
		t.Fatalf("a title Plex has not got was found: %q", k)
	}
	ss, err := p.seasons(ctx, "20")
	if err != nil || ss[1] != "21" || ss[0] != "22" {
		t.Fatalf("seasons: %v %v", ss, err)
	}
	// Each picture sent is locked straight after, on its own library, and its address kept.
	if mark, err := p.upload(ctx, "10", "poster", []byte("\xff\xd8jpeg")); err != nil || mark != "/library/metadata/10/thumb/111" {
		t.Fatalf("poster: %q %v", mark, err)
	}
	if mark, err := p.upload(ctx, "21", "backdrop", []byte("\x89PNGdata")); err != nil || mark != "/library/metadata/21/art/212" {
		t.Fatalf("background: %q %v", mark, err)
	}
	want := []string{
		"/library/metadata/10/posters image/jpeg 6",
		"PUT /library/sections/1/all?id=10&thumb.locked=1&type=1",
		"/library/metadata/21/arts image/png 8",
		"PUT /library/sections/2/all?art.locked=1&id=21&type=3",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("uploads:\n got %v\nwant %v", got, want)
	}
	// Which poster Plex uses: an uploaded one, or one it found itself.
	if up, mark, err := p.usesUpload(ctx, "10"); err != nil || !up || mark != "/library/metadata/10/thumb/111" {
		t.Fatalf("an uploaded poster in use: %v %q %v", up, mark, err)
	}
	if up, _, err := p.usesUpload(ctx, "21"); err != nil || up {
		t.Fatalf("Plex's own poster in use read as an upload: %v %v", up, err)
	}
	// The copy HolyArrs takes of Plex's poster is named as HolyArrs names it.
	if name, err := p.copyName(ctx, "10"); err != nil || name != hubArtName([]byte("resized /library/metadata/10/thumb/111")) {
		t.Fatalf("copy name: %q %v", name, err)
	}
	if p.mark("10") != "" {
		t.Fatal("an address was known before Plex's list said it")
	}
	if n, problem := p.state(); n != 2 || problem != "" {
		t.Fatalf("state: %d %q", n, problem)
	}
	wrong := newPlex(srv.URL, "wrong")
	wrong.bad = ""
	if err := wrong.load(ctx, true); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("a wrong token: %v", err)
	}
	if newPlex("", "tok").on() || newPlex("x", "").on() {
		t.Fatal("Plex counted as set up with half its settings")
	}
}

func TestFitBytes(t *testing.T) {
	// A noisy picture is the hardest kind to make small.
	im := image.NewRGBA(image.Rect(0, 0, 1000, 1500))
	seed := uint32(1)
	for i := range im.Pix {
		seed = seed*1664525 + 1013904223
		im.Pix[i] = byte(seed >> 24)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, im, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if buf.Len() <= hubBytes {
		t.Fatal("the test picture is not big enough")
	}
	out, err := fitBytes(buf.Bytes(), hubBytes)
	if err != nil || len(out) > hubBytes {
		t.Fatalf("got %d bytes, %v", len(out), err)
	}
	if kept, err := fitBytes([]byte("tiny"), hubBytes); err != nil || string(kept) != "tiny" {
		t.Fatal("a picture that fits must be left alone")
	}
}

func TestPlexFileQuality(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/library/metadata/50/allLeaves":
			io.WriteString(w, `{"MediaContainer":{"Metadata":[
				{"ratingKey":"51","Media":[{"videoResolution":"4k"}]},
				{"ratingKey":"52","Media":[{"videoResolution":"4k"}]},
				{"ratingKey":"53","Media":[{"videoResolution":"1080"}]}]}}`)
		case "/library/metadata/51":
			io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"51","Media":[{"videoResolution":"4k","audioCodec":"truehd","Part":[{"Stream":[
				{"streamType":1,"displayTitle":"4K DoVi/HDR10 (HEVC Main 10)","DOVIPresent":true},
				{"streamType":2,"codec":"truehd","selected":true,"extendedDisplayTitle":"English (TRUEHD 7.1 + Atmos)"}]}]}]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := newPlex(srv.URL, "tok")
	p.bad = ""
	q, err := p.fileQuality(context.Background(), "50", false)
	if err != nil {
		t.Fatal(err)
	}
	if q.Resolution != 2160 || !q.Atmos || !strings.HasSuffix(resolutionBadge(q), "4kdvhdr.png") || !strings.HasSuffix(audioBadge(q), "truehd_atmos.png") {
		t.Fatalf("got %+v, %s, %s", q, resolutionBadge(q), audioBadge(q))
	}
}

func TestMoreBadges(t *testing.T) {
	all := defaultLayout()
	for _, b := range all.all() {
		b.On = true
	}
	got := map[string]bool{}
	for _, p := range plan(sampleQuality, all) {
		got[p.name] = true
		if p.im == nil && p.text == "" {
			t.Fatalf("%s has nothing to show", p.name)
		}
	}
	for _, want := range []string{"resolution", "audio", "imdb", "rt", "metacritic", "letterboxd", "tmdb", "audience", "trakt",
		"content_rating", "edition", "language", "source", "runtime", "versions", "audio_langs", "sub_langs", "status", "episodes", "new",
		"hdr", "streaming", "network", "studio", "trending", "popular", "oscar_winner", "oscar_nominee", "emmy_winner", "imdb_top250"} {
		if !got[want] {
			t.Errorf("no %s badge", want)
		}
	}
	// Words alone must draw too.
	im := image.NewRGBA(image.Rect(0, 0, 600, 900))
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, im, nil)
	if _, err := addBadges(buf.Bytes(), sampleQuality, all, true); err != nil {
		t.Fatal(err)
	}
	if editionOf("Blade.Runner.1982.The.Final.Cut.2160p") != "final" || sourceOf("2160p_web") != "WEB" || ratingBadge("TV-MA") == "" {
		t.Fatal("edition, source or rating not recognised")
	}
	var found []quality
	var raw any
	_ = json.Unmarshal([]byte(`{"slots":[{"file":{"Quality":{"resolution":2160},"release_name":"Film.Extended.2160p","added_at":"2026-12-07T21:43:09.8Z",
		"MediaInfo":{"audio_languages":["en","it"],"subtitle_languages":["en","it","fr"],"step":"2160p_bluray","runtime_seconds":7200}}}]}`), &raw)
	collect(raw, &found)
	if len(found) != 1 || found[0].Edition != "extended" || found[0].AudioLangs != 2 || found[0].SubLangs != 3 || found[0].Source != "BluRay" || found[0].Runtime != 120 || found[0].Added.IsZero() {
		t.Fatalf("file facts: %+v", found)
	}
}

func TestLogosAndAwards(t *testing.T) {
	for folder, names := range map[string][]string{
		"streaming": {"Netflix", "Disney Plus", "Amazon Prime Video", "Apple TV+", "Max", "Paramount Plus Essential"},
		"network":   {"HBO", "AMC"},
		"studio":    {"Warner Bros. Pictures"},
	} {
		for _, n := range names {
			if findLogo(folder, n) == "" {
				t.Errorf("no %s logo for %s", folder, n)
			}
		}
	}
	if brandKey("Apple TV+") != brandKey("Apple TV") || brandKey("Disney Channel") == brandKey("Disney+") {
		t.Error("brands mixed up")
	}
	w := readAwards("Won 7 Oscars. 21 wins & 31 nominations total")
	n := readAwards("Nominated for 3 Oscars. 5 wins")
	e := readAwards("Won 2 Primetime Emmys. 10 wins")
	if !w.Oscar || w.Nominee || !n.Nominee || n.Oscar || !e.Emmy {
		t.Errorf("awards misread: %+v %+v %+v", w, n, e)
	}
	// An Oscar winner and an Emmy winner in one corner: only one ribbon.
	lay := defaultLayout()
	lay.OscarWin.On, lay.Emmy.On = true, true
	if got := plan(quality{OscarWin: true, EmmyWin: true}, lay); len(got) != 1 || got[0].name != "oscar_winner" {
		t.Errorf("ribbons: %+v", got)
	}
}

func TestAutoCollections(t *testing.T) {
	for in, want := range map[string]string{
		"https://mdblist.com/lists/sica666/marvel-chronological-order": "mdblist:sica666/marvel-chronological-order",
		"https://trakt.tv/users/someone/lists/best-of?sort=rank":       "trakt:someone/best-of",
		"https://trakt.tv/lists/12345":                                 "trakt:12345",
		"34725":                                                        "mdblist:34725",
	} {
		if got, ok := parseList(in); !ok || got != want {
			t.Errorf("parseList(%q) = %q %v", in, got, ok)
		}
	}
	if _, ok := parseList("https://example.com/../x"); ok {
		t.Error("a strange address was taken for a list")
	}
	it, ok := readItem(json.RawMessage(`{"ratingKey":"7","guid":"plex://movie/abc","title":"Alien","year":1979,"contentRating":"au/M","studio":"Brandywine",
		"Genre":[{"tag":"Horror"},{"tag":"Science Fiction"}],"Director":[{"tag":"Ridley Scott"}],"Country":[{"tag":"United Kingdom"}],
		"Media":[{"videoResolution":"4k"}],"Guid":[{"id":"imdb://tt0078748"},{"id":"tmdb://348"}]}`))
	if !ok || it.TMDB != 348 || it.IMDb != "tt0078748" || it.Res != "4k" || len(it.Genres) != 2 || it.Year != 1979 {
		t.Fatalf("item misread: %+v", it)
	}
	sec := section{Key: "1", Kind: "movie", Items: []libItem{it,
		{Key: "8", Title: "Aliens", Year: 1986, TMDB: 679, IMDb: "tt0090605", Genres: []string{"Action", "horror"}, Res: "1080", Rating: "M"},
		{Key: "9", Title: "Heat", Year: 1995, TMDB: 949, IMDb: "tt0113277", Genres: []string{"Crime"}, Res: "1080", Rating: "MA15+"}}}
	cfg := autoCfg{Sets: map[string]setCfg{"content.genre": {On: true, Min: 2}, "content.franchise": {On: true}, "time.decade": {On: true, Min: 1},
		"media.resolution": {On: true}, "location.language": {On: true, Min: 1}, "production.streaming": {On: true, Min: 1},
		"award.oscar_winners": {On: true}, "award.oscar_nominees": {On: true}, "chart.imdb_top250": {On: true}, "chart.tmdb_popular": {On: true}, "chart.letterboxd_top250": {On: true}},
		Lists: []listCfg{{Name: "Mine", Ref: "trakt:me/mine"}}}
	src := sources{facts: map[string]fact{"movie:348": {ID: 8091, Name: "Alien Collection", Lang: "en", Prov: []string{"Hulu"}}, "movie:679": {ID: 8091, Name: "Alien Collection", Lang: "en"}, "movie:949": {Lang: "fr"}},
		awards: map[string]award{"tt0078748": {Oscar: true, Nominee: true}, "tt0090605": {Nominee: true}},
		charts: map[string]map[int64]bool{"chart.tmdb_popular|movie": {949: true}, "chart.tmdb_popular|show": {348: true}},
		lists: map[string][]entry{"chart.imdb_top250": {{IMDb: "tt0113277", Kind: "movie"}, {IMDb: "tt9999999", Kind: "movie"}},
			listKey("trakt:me/mine"): {{TMDB: 679, Kind: "movie"}, {TMDB: 348, Kind: "show"}}},
		failed: map[string]string{"chart.letterboxd_top250": "no key"}}
	got := map[string]int{}
	for _, g := range build(sec, cfg, src) {
		got[g.Name] = len(g.Keys)
	}
	want := map[string]int{"Horror": 2, "Alien Collection": 2, "1970s": 1, "1980s": 1, "1990s": 1, "4K": 1, "1080p": 2, "IMDb Top 250": 1, "Popular": 1, "Mine": 1,
		"French": 1, "Hulu": 1, "Oscar Winners": 1, "Oscar Nominees": 1}
	for in, out := range map[string]string{"Netflix": "Netflix", "Disney Plus": "Disney+", "Max": "Max", "HBO Max": "Max", "Amazon Prime Video": "Prime Video", "Paramount+ Amazon Channel": "", "Cinemax": "", "Peacock Premium": "Peacock", "Apple TV Plus": "Apple TV+"} {
		if streamer(in) != out {
			t.Errorf("streamer(%q) = %q, want %q", in, streamer(in), out)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("collections:\n got %v\nwant %v", got, want)
	}
	c, _ := cleanAutoCfg(autoCfg{Sets: map[string]setCfg{"content.genre": {On: true, Min: 9999}, "nonsense": {On: true}},
		Lists: []listCfg{{Name: " A ", Ref: "12"}, {Name: "", Ref: "13"}, {Name: "B", Ref: "http://evil/x"}}})
	if len(c.Sets) != 1 || c.Sets["content.genre"].Min != 500 || len(c.Lists) != 1 || c.Lists[0].Ref != "mdblist:12" || c.Lists[0].Name != "A" {
		t.Errorf("choices not cleaned: %+v", c)
	}
}

// A list of the owner's own that can't be saved is named on the page, and the
// others are saved all the same.
func TestSaveNamesLostLists(t *testing.T) {
	long := strings.Repeat("映", 120) // 360 bytes
	var many []listCfg
	for i := 1; i <= 41; i++ {
		many = append(many, listCfg{Name: fmt.Sprintf("List %d", i), Ref: strconv.Itoa(i)})
	}
	for _, c := range []struct {
		name string
		in   []listCfg
		kept int
		lost []string
	}{
		{"none at all", nil, 0, nil},
		{"all well", []listCfg{{" Heist ", "https://trakt.tv/users/me/lists/heist"}, {"Xmas", "12"}}, 2, nil},
		{"120 letters", []listCfg{{long, "12"}}, 1, nil},
		{"121 letters", []listCfg{{long + "画", "12"}, {"Xmas", "13"}}, 1, []string{long + "画"}},
		{"not a list", []listCfg{{"Xmas", "12"}, {"Evil", "https://example.com/x"}}, 1, []string{"Evil"}},
		{"the same list under two names", []listCfg{{"Xmas", "12"}, {"Christmas", "mdblist:12"}}, 1, []string{"Christmas"}},
		{"the same list twice", []listCfg{{"Xmas", "12"}, {"Xmas", "12"}}, 1, []string{"Xmas"}},
		{"too many", many, 40, []string{"List 41"}},
	} {
		a := &app{st: openStore(t.TempDir()), plex: newPlex("", ""), more: newExtra("", "")}
		js, err := json.Marshal(c.in)
		if err != nil {
			t.Fatal(err)
		}
		v := a.view(context.Background(), "acsave", []string{"0.1", "0", "x" + base64.RawURLEncoding.EncodeToString(js)})
		if got := len(a.st.autoColl().Lists); got != c.kept || v["saved"] != true {
			t.Errorf("%s: %d lists kept, want %d; saved %v", c.name, got, c.kept, v["saved"])
		}
		problem, _ := v["error"].(string)
		if (problem != "") != (len(c.lost) > 0) {
			t.Errorf("%s: the page says %q", c.name, problem)
		}
		if n := strings.Count(problem, " ("); n != len(c.lost) {
			t.Errorf("%s: %d reasons for %d lists: %s", c.name, n, len(c.lost), problem)
		}
		for _, l := range c.lost {
			if !strings.Contains(problem, "“"+l+"” (") {
				t.Errorf("%s: the page does not name %s: %s", c.name, l, problem)
			}
		}
	}
}

func TestImportFromPostarr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"id":1,"kind":"movie","name":"Alien","tmdb_id":348},{"id":2,"kind":"show","name":"Ahsoka","tmdb_id":114461},{"id":3,"kind":"movie","name":"Heat","tmdb_id":949},{"id":4,"kind":"movie","name":"Upload","tmdb_id":77}]`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	a := &app{tmdb: newTMDB("", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(srv.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex("", ""), more: newExtra("", "")}
	if v := a.importView(context.Background(), importWhat{true, true, true}, false); v["missing"] != true {
		t.Fatalf("with no file the page should say so: %v", v)
	}
	a.st.choose(3, "poster", "mine123456.jpg", false, "s", "s") // already picked here by hand
	export := `{"format":"postarr-export","version":1,"appVersion":"1.9.0","madeUtc":"2026-12-09T00:00:00Z",
	 "overlays":{"resolutionEnabled":true,"imdbRatingEnabled":true,"audioCodecEnabled":false,"imdbRatingPos":{"x":0.27,"y":0.30},"resolutionPos":{"x":0.04,"y":0.05},"pillOpacity":0.5,"badgeSizePct":33},
	 "overlayDefaults":{"imdbRatingPos":{"x":0.17,"y":0.30},"resolutionPos":{"x":0.04,"y":0.05},"pillOpacity":0.78,"badgeSizePct":22},
	 "titles":[
	  {"kind":"movie","title":"Alien","tmdb":348,"poster":"https://image.tmdb.org/t/p/original/rBGBbvE28aIcxHnp2VUlfeoRRKI.jpg","posterApplied":true,"backdrop":"https://assets.fanart.tv/fanart/alien-1.jpg","backdropApplied":true},
	  {"kind":"show","title":"Ahsoka","tmdb":114461,"poster":"https://assets.fanart.tv/fanart/ahsoka-643107c5a9abe.jpg","posterApplied":true,"seasons":[{"n":1,"poster":"https://artworks.thetvdb.com/banners/v4/season/1/posters/a.jpg","applied":true},{"n":2,"poster":"https://image.tmdb.org/t/p/original/abcdef123.jpg","applied":false}]},
	  {"kind":"movie","title":"Heat","tmdb":949,"poster":"https://image.tmdb.org/t/p/original/other12345.jpg","posterApplied":true},
	  {"kind":"movie","title":"Upload","tmdb":77,"poster":"/local/upload.jpg","posterApplied":true},
	  {"kind":"movie","title":"Suggested","tmdb":348000,"poster":"https://image.tmdb.org/t/p/original/zzzzzz1234.jpg","posterApplied":true},
	  {"kind":"movie","title":"Never sent","tmdb":77,"poster":"https://image.tmdb.org/t/p/original/zzzzzz1234.jpg","posterApplied":false}],
	 "collectionArt":[{"plexKey":"900","poster":"https://image.tmdb.org/t/p/original/coll123456.jpg","tmdb":8091}],
	 "autoCollections":{"sets":[{"key":"time.decade","enabled":true,"minItems":5},{"key":"content.genre","enabled":false},{"key":"made.up","enabled":true}],
	  "custom":[{"id":"c1","name":"Marvel","enabled":true,"source":"mdblist","listRef":"https://mdblist.com/lists/someone/marvel"},{"id":"c2","name":"Typed","enabled":true,"source":"titles","listRef":""}]},
	 "managed":[{"section":"1","setKey":"time.decade","collectionKey":"1990","title":"1990s","id":"501"},{"section":"1","setKey":"custom","collectionKey":"c1","title":"Marvel","id":"502"},
	  {"section":"1","setKey":"custom","collectionKey":"c2","title":"Typed","id":"503"},{"section":"1","setKey":"made.up","collectionKey":"x","title":"X","id":"504"}]}`
	if err := os.WriteFile(dir+"/postarr-export.json", []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(dir + "/postarr.json")
	p, err := a.importRun(context.Background(), importWhat{true, true, true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Posters != 2 || p.Backdrops != 1 || p.Seasons != 1 || p.Already != 1 || p.NotApplied != 1 || p.NoMatchN != 1 || p.NoFetchN != 1 || p.CollArt != 1 ||
		p.BadgesOn != 2 || p.Sets != 1 || p.Lists != 1 || p.Managed != 2 || p.Foreign != 2 {
		t.Fatalf("plan: %+v", p)
	}
	if after, _ := os.ReadFile(dir + "/postarr.json"); string(after) != string(before) || a.st.chosen(1).Poster != "" {
		t.Fatal("looking at an import must not change anything")
	}
	if _, err := a.importRun(context.Background(), importWhat{true, true, true}, true); err != nil {
		t.Fatal(err)
	}
	if c := a.st.chosen(1); c.Poster != "rBGBbvE28aIcxHnp2VUlfeoRRKI.jpg" || c.Auto || !c.Adopt || c.Backdrop != "https://assets.fanart.tv/fanart/alien-1.jpg" {
		t.Errorf("Alien: %+v", c)
	}
	if c := a.st.chosen(2); c.Poster != "https://assets.fanart.tv/fanart/ahsoka-643107c5a9abe.jpg" || !c.Seasons["1"].Hand || !c.Seasons["1"].Adopt || c.Seasons["2"].File != "" {
		t.Errorf("Ahsoka: %+v", c)
	}
	if c := a.st.chosen(3); c.Poster != "mine123456.jpg" || c.Adopt {
		t.Errorf("a poster picked here must be left alone: %+v", c)
	}
	if a.st.chosen(4).Poster != "" {
		t.Error("a picture that cannot be fetched again must not be recorded")
	}
	lay := a.st.layout()
	if !lay.IMDb.On || lay.Audio.On || lay.opacity() != 50 || lay.size() != 150 || lay.IMDb.X != 0.27 || lay.IMDb.Y != 0.30 || lay.Resolution.X != 0.04 {
		t.Errorf("badges: imdb %+v opacity %d size %d", lay.IMDb, lay.opacity(), lay.size())
	}
	cfg := a.st.autoColl()
	if !cfg.Sets["time.decade"].On || cfg.Sets["time.decade"].Min != 5 || cfg.Keep || len(cfg.Lists) != 1 || cfg.Lists[0].Ref != "mdblist:someone/marvel" ||
		cfg.Managed["501"].Set != "time.decade" || cfg.Managed["502"].Set != listKey("mdblist:someone/marvel") || len(cfg.Managed) != 2 {
		t.Errorf("collections: %+v", cfg)
	}
	if a.st.coll("900").Poster != "coll123456.jpg" {
		t.Error("collection poster not brought over")
	}
	// A second import finds nothing new to do for the artwork.
	if p, _ := a.importRun(context.Background(), importWhat{true, false, false}, false); p.Posters != 0 || p.Already != 3 {
		t.Errorf("second look: %+v", p)
	}
	// An adopted poster goes to HolyArrs but never to Plex.
	if !pagePath.MatchString("imprun~111.html") || !pagePath.MatchString("import.html") {
		t.Error("the import pages are not allowed")
	}
}

type fakePictures struct{ jpg []byte }

// filePictures answers each picture address with a picture of its own (a
// plain colour made from the address), so different files can be told apart.
type filePictures struct{}

func (filePictures) RoundTrip(r *http.Request) (*http.Response, error) {
	sum := sha256.Sum256([]byte(path.Base(r.URL.Path)))
	img := image.NewRGBA(image.Rect(0, 0, 600, 900))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = sum[0], sum[1], sum[2], 255
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, nil)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(&buf), Request: r}, nil
}

func (f fakePictures) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(f.jpg)), Request: r}, nil
}

// A poster brought over from the Postarr app goes to HolyArrs but not to
// Plex, which has it already; one picked here goes to both.
func TestAdoptedPosterLeavesPlexAlone(t *testing.T) {
	var toHub, toPlex []string
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/artwork") {
			var b struct {
				ID int64 `json:"title_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			toHub = append(toHub, strconv.FormatInt(b.ID, 10))
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer hubSrv.Close()
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"}]}}`)
		case r.URL.Path == "/library/sections/1/all":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"tmdb://348"}]},{"ratingKey":"11","type":"movie","Guid":[{"id":"tmdb://949"}]}]}}`)
		case r.Method == "POST" || r.Method == "PUT":
			toPlex = append(toPlex, r.URL.Path)
		default:
			w.WriteHeader(404)
		}
	}))
	defer plexSrv.Close()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", "")}
	a.plex.bad = ""
	a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
	a.st.setLayout(layout{}) // no badges, so nothing else is asked
	ctx := context.Background()
	a.st.change(func(s *saved) { s.Choices["1"] = choice{Poster: "adopted123.jpg", Adopt: true} })
	alien, heat := title{ID: 1, Kind: "movie", Name: "Alien", TMDB: 348}, title{ID: 2, Kind: "movie", Name: "Heat", TMDB: 949}
	if sent, err := a.syncOne(ctx, alien, false); err != nil || !sent {
		t.Fatalf("first check: %v %v", sent, err)
	}
	if len(toHub) != 1 || len(toPlex) != 0 {
		t.Fatalf("an adopted poster should go to HolyArrs only: hub %v plex %v", toHub, toPlex)
	}
	if c := a.st.chosen(1); c.Adopt || c.Auto || c.Sig == "" || c.PlexSig != c.Sig {
		t.Fatalf("after the first check: %+v", c)
	}
	if sent, _ := a.syncOne(ctx, alien, false); sent || len(toHub) != 1 || len(toPlex) != 0 {
		t.Fatalf("a second check should do nothing: hub %v plex %v", toHub, toPlex)
	}
	// Automatic mode leaves it alone too.
	if sent, _ := a.syncOne(ctx, alien, true); sent || a.st.chosen(1).Poster != "adopted123.jpg" || len(toPlex) != 0 {
		t.Fatalf("automatic mode touched an imported poster: plex %v", toPlex)
	}
	// One picked here goes to both.
	if _, err := a.draw(ctx, heat, "poster", "picked1234.jpg", false, false); err != nil {
		t.Fatal(err)
	}
	if len(toHub) != 2 || len(toPlex) != 1 || toPlex[0] != "/library/metadata/11/posters" {
		t.Fatalf("a poster picked here: hub %v plex %v", toHub, toPlex)
	}
}

// fakeMB stands in for an Emby or Jellyfin server: one movie and one show
// that share a TMDB number, the show's seasons, and picture uploads, which
// it notes down. It answers only a request that carries the key the way the
// real server of that kind wants it.
func fakeMB(kind string, uploads *[]string) *httptest.Server {
	return fakeMBBacks(kind, uploads, map[string][]string{})
}

// fakeMBBacks is fakeMB with each item's backgrounds kept in backs, first
// first. Like Jellyfin, the fake Jellyfin adds a background sent to it after
// the others; the fake Emby replaces the first.
func fakeMBBacks(kind string, uploads *[]string, backs map[string][]string) *httptest.Server {
	var mu sync.Mutex
	n := 0
	prefix := ""
	if kind == "emby" {
		prefix = "/emby"
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := r.Header.Get("X-Emby-Token") == "key"
		if kind == "jellyfin" {
			auth := r.Header.Get("Authorization")
			ok = strings.HasPrefix(auth, "MediaBrowser ") && strings.Contains(auth, `Token="key"`)
		}
		if !ok {
			w.WriteHeader(401)
			return
		}
		if r.URL.RawQuery != "" && strings.Contains(r.URL.RawQuery, "key") {
			w.WriteHeader(400) // the key must never travel in the address
			return
		}
		if !strings.HasPrefix(r.URL.Path, prefix+"/") {
			w.WriteHeader(404)
			return
		}
		path, q := strings.TrimPrefix(r.URL.Path, prefix), r.URL.Query()
		switch {
		case path == "/Items" && q.Get("ParentId") == "s1":
			_, _ = io.WriteString(w, `{"Items":[{"Id":"s1a","Type":"Season","IndexNumber":1},{"Id":"s1b","Type":"Season","IndexNumber":0},{"Id":"odd","Type":"Season"}]}`)
		case path == "/Items" && q.Get("Recursive") == "true":
			if q.Get("StartIndex") != "0" {
				_, _ = io.WriteString(w, `{"Items":[],"TotalRecordCount":3}`)
				return
			}
			_, _ = io.WriteString(w, `{"Items":[{"Id":"m1","Type":"Movie","ProviderIds":{"Tmdb":"603","Imdb":"tt1"}},{"Id":"s1","Type":"Series","ProviderIds":{"tmdb":"603","Tvdb":"9"}},{"Id":"b1","Type":"BoxSet","ProviderIds":{"Tmdb":"77"}}],"TotalRecordCount":3}`)
		case r.Method == "GET" && strings.HasPrefix(path, "/Items/") && strings.HasSuffix(path, "/Images"):
			mu.Lock()
			defer mu.Unlock()
			item := strings.Split(path, "/")[2]
			var list []string
			for i, p := range backs[item] {
				list = append(list, fmt.Sprintf(`{"ImageType":"Backdrop","ImageIndex":%d,"Path":%q}`, i, p))
			}
			list = append(list, `{"ImageType":"Primary","Path":"/config/metadata/poster.jpg"}`)
			_, _ = io.WriteString(w, "["+strings.Join(list, ",")+"]")
		case r.Method == "POST" && strings.HasSuffix(path, "/Index"):
			mu.Lock()
			defer mu.Unlock()
			parts := strings.Split(path, "/") // /Items/{id}/Images/Backdrop/{i}/Index
			item, from := parts[2], parts[5]
			i, err := strconv.Atoi(from)
			if err != nil || i >= len(backs[item]) || r.URL.Query().Get("newIndex") != "0" {
				w.WriteHeader(400)
				return
			}
			b := backs[item]
			moved := b[i]
			backs[item] = append([]string{moved}, append(append([]string{}, b[:i]...), b[i+1:]...)...)
			w.WriteHeader(204)
		case r.Method == "POST" && strings.HasPrefix(path, "/Items/"):
			if strings.Contains(path, "/Images/Backdrop") {
				mu.Lock()
				item := strings.Split(path, "/")[2]
				n++
				p := fmt.Sprintf("/config/metadata/%s/backdrop%d.jpg", item, n)
				if kind == "emby" && len(backs[item]) > 0 {
					backs[item][0] = p
				} else {
					backs[item] = append(backs[item], p)
				}
				mu.Unlock()
			}
			b, _ := io.ReadAll(r.Body)
			raw, err := base64.StdEncoding.DecodeString(string(b))
			if err != nil {
				w.WriteHeader(400) // both servers want the picture as base64 text
				return
			}
			*uploads = append(*uploads, path+" "+r.Header.Get("Content-Type")+" "+strconv.Itoa(len(raw)))
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
}

// Emby and Jellyfin take the same calls; how the key is sent, and Emby's
// /emby in front of every call, are what differ.
func TestEmbyAndJellyfin(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"emby", "jellyfin"} {
		var got []string
		srv := fakeMB(kind, &got)
		mk := newEmby
		if kind == "jellyfin" {
			mk = newJellyfin
		}
		// The test server lives at a numbered address, which the real thing refuses.
		if mk(srv.URL, "key").load(ctx, true) == nil {
			t.Fatalf("%s: a numbered address should be refused", kind)
		}
		m := mk(srv.URL+"/", " key ")
		m.bad = ""
		if m.id() != kind || !m.on() {
			t.Fatalf("%s: id %q on %v", kind, m.id(), m.on())
		}
		// The same TMDB number is a movie and a show: each finds its own.
		if k, err := m.find(ctx, title{Kind: "movie", TMDB: 603}); err != nil || k != "m1" {
			t.Fatalf("%s movie: %q %v", kind, k, err)
		}
		if k, _ := m.find(ctx, title{Kind: "show", TMDB: 603}); k != "s1" {
			t.Fatalf("%s show: %q", kind, k)
		}
		if k, _ := m.find(ctx, title{Kind: "movie", IMDb: "tt1"}); k != "m1" {
			t.Fatalf("%s by imdb: %q", kind, k)
		}
		if k, _ := m.find(ctx, title{Kind: "movie", TMDB: 77}); k != "" {
			t.Fatalf("%s: a collection was taken for a movie: %q", kind, k)
		}
		ss, err := m.seasons(ctx, "s1")
		if err != nil || len(ss) != 2 || ss[1] != "s1a" || ss[0] != "s1b" {
			t.Fatalf("%s seasons: %v %v", kind, ss, err)
		}
		if err := m.upload(ctx, "m1", "poster", []byte("\xff\xd8jpeg")); err != nil {
			t.Fatal(err)
		}
		if err := m.upload(ctx, "s1a", "backdrop", []byte("\x89PNGdata")); err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != "/Items/m1/Images/Primary image/jpeg 6" || got[1] != "/Items/s1a/Images/Backdrop/0 image/png 8" {
			t.Fatalf("%s uploads: %v", kind, got)
		}
		if n, problem := m.state(); n != 2 || problem != "" {
			t.Fatalf("%s state: %d %q", kind, n, problem)
		}
		wrong := mk(srv.URL, "wrong")
		wrong.bad = ""
		if err := wrong.load(ctx, true); err == nil || !strings.Contains(err.Error(), "API key") {
			t.Fatalf("%s, a wrong key: %v", kind, err)
		}
		if mk("", "key").on() || mk("x", "").on() {
			t.Fatalf("%s counted as set up with half its settings", kind)
		}
		srv.Close()
	}
	// An Emby address copied with /emby on the end still works.
	if m := newEmby("http://emby:8096/emby/", "k"); m.base != "http://emby:8096" {
		t.Fatalf("emby address: %q", m.base)
	}
}

// A poster goes to every media server that has the title, once; each server
// is remembered on its own, and a season poster follows the same rule.
func TestPostersGoToEveryServer(t *testing.T) {
	var toHub int
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/artwork") {
			toHub++
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer hubSrv.Close()
	var toPlex, toJelly, toEmby []string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"}]}}`)
		case r.URL.Path == "/library/sections/1/all":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"tmdb://603"}]}]}}`)
		case r.Method == "POST" || r.Method == "PUT":
			toPlex = append(toPlex, r.URL.Path)
		default:
			w.WriteHeader(404)
		}
	}))
	defer plexSrv.Close()
	jellySrv, embySrv := fakeMB("jellyfin", &toJelly), fakeMB("emby", &toEmby)
	defer jellySrv.Close()
	defer embySrv.Close()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	jelly, emby := newJellyfin(jellySrv.URL, "key"), newEmby(embySrv.URL, "key")
	jelly.bad, emby.bad = "", ""
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", ""),
		servers: []server{emby, newJellyfin("", ""), jelly}} // the middle one is not set up, and is passed over
	a.plex.bad = ""
	a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
	a.st.setLayout(layout{}) // no badges, so nothing else is asked
	ctx := context.Background()

	// A poster brought over from the Postarr app: Plex has it, the others do not.
	a.st.change(func(s *saved) { s.Choices["1"] = choice{Poster: "adopted123.jpg", Adopt: true} })
	movie := title{ID: 1, Kind: "movie", Name: "The Matrix", TMDB: 603}
	if sent, err := a.syncOne(ctx, movie, false); err != nil || !sent {
		t.Fatalf("first check: %v %v", sent, err)
	}
	if toHub != 1 || len(toPlex) != 0 || len(toJelly) != 1 || len(toEmby) != 1 || toJelly[0] != "/Items/m1/Images/Primary image/jpeg "+strconv.Itoa(buf.Len()) {
		t.Fatalf("an imported poster: hub %d plex %v jellyfin %v emby %v", toHub, toPlex, toJelly, toEmby)
	}
	c := a.st.chosen(1)
	if c.Sig == "" || c.Sent["jellyfin"] != c.Sig || c.Sent["emby"] != c.Sig || len(c.Sent) != 2 {
		t.Fatalf("what was sent was not written down: %+v", c)
	}
	if sent, _ := a.syncOne(ctx, movie, false); sent || toHub != 1 || len(toJelly) != 1 || len(toEmby) != 1 {
		t.Fatalf("a second check should do nothing: hub %d jellyfin %v emby %v", toHub, toJelly, toEmby)
	}
	// A server that missed the poster gets it at the next check, and only that one.
	a.st.setSent(1, "emby", "")
	if sent, _ := a.syncOne(ctx, movie, false); !sent || toHub != 1 || len(toPlex) != 0 || len(toJelly) != 1 || len(toEmby) != 2 {
		t.Fatalf("catching one server up: hub %d plex %v jellyfin %v emby %v", toHub, toPlex, toJelly, toEmby)
	}
	// A background goes to all of them.
	if _, err := a.draw(ctx, movie, "backdrop", "backdrop12.jpg", false, false); err != nil {
		t.Fatal(err)
	}
	if len(toPlex) != 1 || toPlex[0] != "/library/metadata/10/arts" || len(toJelly) != 2 || !strings.HasPrefix(toJelly[1], "/Items/m1/Images/Backdrop/0 ") || len(toEmby) != 3 {
		t.Fatalf("a background: plex %v jellyfin %v emby %v", toPlex, toJelly, toEmby)
	}
	if c := a.st.chosen(1); c.BackSent["jellyfin"] != "backdrop12.jpg" || c.BackSent["emby"] != "backdrop12.jpg" {
		t.Fatalf("where the background went was not written down: %+v", c.BackSent)
	}
	if sent, _ := a.syncOne(ctx, movie, false); sent || len(toJelly) != 2 || len(toEmby) != 3 {
		t.Fatalf("the background went again: jellyfin %v emby %v", toJelly, toEmby)
	}
	// A server that hasn't got the background (set up after it was picked)
	// gets it at the next check; HolyArrs, Plex and the others are left be.
	a.st.change(func(s *saved) {
		c := s.Choices["1"]
		c.BackSent = map[string]string{"jellyfin": "backdrop12.jpg"}
		s.Choices["1"] = c
	})
	// (HolyArrs has had two: the poster, then the background.)
	if sent, err := a.syncOne(ctx, movie, false); err != nil || !sent || toHub != 2 || len(toPlex) != 1 || len(toJelly) != 2 || len(toEmby) != 4 || !strings.HasPrefix(toEmby[3], "/Items/m1/Images/Backdrop/0 ") {
		t.Fatalf("catching a background up: %v %v hub %d plex %v jellyfin %v emby %v", sent, err, toHub, toPlex, toJelly, toEmby)
	}
	if sent, _ := a.syncOne(ctx, movie, false); sent {
		t.Fatal("the background went a second time")
	}

	// The show is in Jellyfin and Emby but not in Plex: its seasons are still found.
	show := title{ID: 2, Kind: "show", Name: "The Matrix (series)", TMDB: 603}
	a.st.change(func(s *saved) {
		s.Choices["2"] = choice{Poster: "showpost12.jpg", Seasons: map[string]seasonPick{"1": {File: "season0001.jpg", Hand: true}}}
	})
	toJelly, toEmby = nil, nil
	if sent, err := a.syncOne(ctx, show, false); err != nil || !sent {
		t.Fatalf("the show: %v %v", sent, err)
	}
	want := []string{"/Items/s1/Images/Primary", "/Items/s1a/Images/Primary"}
	for name, got := range map[string][]string{"jellyfin": toJelly, "emby": toEmby} {
		if len(got) != 2 || !strings.HasPrefix(got[0], want[0]+" ") || !strings.HasPrefix(got[1], want[1]+" ") {
			t.Fatalf("%s got %v, want the show's poster then season 1's", name, got)
		}
	}
	if p := a.st.chosen(2).Seasons["1"]; p.Sent["jellyfin"] == "" || p.Sent["emby"] == "" || p.Sig != "" || !p.Hand {
		t.Fatalf("the season poster was not written down: %+v", p)
	}
	if sent, _ := a.syncOne(ctx, show, false); sent || len(toJelly) != 2 || len(toEmby) != 2 {
		t.Fatalf("a second check of the show should do nothing: jellyfin %v emby %v", toJelly, toEmby)
	}
	// Picking a season poster by hand sends it again, everywhere it can go.
	if err := a.drawSeason(ctx, show, 1, "season0002.jpg", false); err != nil {
		t.Fatal(err)
	}
	if len(toJelly) != 3 || len(toEmby) != 3 || a.st.chosen(2).Seasons["1"].File != "season0002.jpg" {
		t.Fatalf("a season poster picked by hand: jellyfin %v emby %v", toJelly, toEmby)
	}
	if err := a.drawSeason(ctx, show, 7, "season0003.jpg", false); err == nil {
		t.Fatal("a season no server has was sent somewhere")
	}
}

func TestActivityFeed(t *testing.T) {
	f := &feed{}
	fmt.Fprintf(f, "first\n")
	fmt.Fprintf(f, "MDBList: Get \"https://api.mdblist.com/user?apikey=SECRET1&x=1\": timeout\n")
	fmt.Fprintf(f, "plex token=SECRET2 api_key=SECRET3\n\n")
	got := f.recent(10)
	if len(got) != 3 || got[2].Text != "first" {
		t.Fatalf("not newest first: %+v", got)
	}
	for _, l := range got {
		if strings.Contains(l.Text, "SECRET") {
			t.Fatalf("a key was kept: %q", l.Text)
		}
	}
	if !strings.Contains(got[1].Text, "apikey=…&x=1") {
		t.Fatalf("redaction went too far: %q", got[1].Text)
	}
	for i := 0; i < feedKeep+50; i++ {
		fmt.Fprintf(f, "line %d\n", i)
	}
	if all := f.recent(1000); len(all) != feedKeep || all[0].Text != fmt.Sprintf("line %d", feedKeep+49) {
		t.Fatalf("kept %d lines, newest %q", len(all), all[0].Text)
	}

	// The Automatic page carries the feed and the title being worked on, and
	// its reload address (auto~r<n>) changes nothing.
	activity = &feed{}
	fmt.Fprintf(activity, "Heat: new poster saved to HolyArrs and Plex (300 KB, 2 badges, file)\n")
	fmt.Fprintf(activity, "Alien: the poster could not be sent to Plex: 500\n")
	a := &app{tmdb: newTMDB("", ""), jobs: map[string]*applyJob{}, st: openStore(""), ctx: context.Background(), pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex("", ""), more: newExtra("", "")}
	a.state = runState{Running: true, Done: 120, Total: 1824, Changed: 37, Failed: 1, Now: "Mary Queen of Scots"}
	pl, _ := json.Marshal(map[string]string{"path": "auto~r1733712345678.html"})
	b, err := a.pageFile(context.Background(), job{Op: "file", Payload: pl})
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{`"feed":[`, `Alien: the poster could not be sent`, `"now":"Mary Queen of Scots"`, `"done":120`} {
		if !strings.Contains(out, want) {
			t.Fatalf("the page lacks %s", want)
		}
	}
	if a.again || a.st.auto() {
		t.Fatal("reloading the page started or changed something")
	}
	if p := os.Getenv("POSTARR_DUMP"); p != "" {
		_ = os.WriteFile(p, b, 0o644)
	}
}

// The "Choose poster" entry in a title's More menu: HolyArrs 1.4.0 takes it,
// an older HolyArrs refuses the list (400) and gets it again without, and
// the page it opens is served and moves on to the picker.
func TestTitleAction(t *testing.T) {
	for _, newer := range []bool{true, false} {
		var sent [][]map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut || r.URL.Path != "/api/v1/plugin-hooks/pages" {
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var pages []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&pages)
			sent = append(sent, pages)
			for _, p := range pages {
				if _, ok := p["on_titles"]; ok && !newer {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"unknown field on_titles"}`)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		a := &app{hub: newHub(srv.URL, "x")}
		if err := a.declarePages(context.Background()); err != nil {
			t.Fatalf("newer=%v: %v", newer, err)
		}
		srv.Close()
		want := 1
		if !newer {
			want = 2
		}
		if len(sent) != want {
			t.Fatalf("newer=%v: sent the list %d times, want %d", newer, len(sent), want)
		}
		last := sent[len(sent)-1]
		if last[0]["file"] != "index.html" {
			t.Fatalf("the library page went missing: %v", last)
		}
		if newer {
			if len(last) != 2 || last[1]["file"] != "choose.html" || fmt.Sprint(last[1]["on_titles"]) != "[movie show]" || last[1]["title"] != "Choose poster" {
				t.Fatalf("the title action is wrong: %v", last)
			}
		} else if len(last) != 1 {
			t.Fatalf("an older HolyArrs was sent the title action again: %v", last)
		}
	}
	if hubStatus(errors.New("x")) != 0 {
		t.Fatal("a plain error read as a HolyArrs answer")
	}

	a := &app{tmdb: newTMDB("", ""), jobs: map[string]*applyJob{}, st: openStore(""), ctx: context.Background(), pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex("", ""), more: newExtra("", "")}
	pl, _ := json.Marshal(map[string]string{"path": "choose.html"})
	b, err := a.pageFile(context.Background(), job{Op: "file", Payload: pl})
	if err != nil || !strings.Contains(string(b), `"view":"choose"`) || !strings.Contains(string(b), "function choose()") {
		t.Fatalf("choose.html: %v", err)
	}
}

// Plex and HolyArrs kept in step: posters sent to Plex are locked; a poster
// Plex swaps on its own goes back to Plex; HolyArrs showing Plex's copy of
// the poster ("Keep pictures the same") is left alone; and HolyArrs' own
// refresh still gets the poster sent again.
func TestPlexAndHolyArrsAgree(t *testing.T) {
	var hubSends int
	names := map[string]string{} // title id -> the poster name HolyArrs shows
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/artwork"):
			var b struct {
				ID    int64  `json:"title_id"`
				Kind  string `json:"kind"`
				Image string `json:"image"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			pic, _ := base64.StdEncoding.DecodeString(b.Image)
			if b.Kind == "poster" {
				names[strconv.FormatInt(b.ID, 10)] = hubArtName(pic)
				hubSends++
			}
			_, _ = io.WriteString(w, `{}`)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/titles/") && !strings.Contains(r.URL.Path[15:], "/"):
			id := r.URL.Path[15:]
			fmt.Fprintf(w, `{"id":%s,"kind":"movie","artwork":["poster:%s.jpg"],"files":[{"resolution":1080}]}`, id, names[id])
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer hubSrv.Close()
	// Plex: item 10 in library 1. thumb is the address of the poster it shows,
	// own whether that poster was uploaded.
	thumb, own, n := "/library/metadata/10/thumb/0", false, 0
	var plexSends int
	var locks []string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"}]}}`)
		case r.URL.Path == "/library/sections/1/all" && r.Method == "GET":
			fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","thumb":%q,"Guid":[{"id":"tmdb://348"}]}]}}`, thumb)
		case r.URL.Path == "/library/sections/1/all" && r.Method == "PUT":
			locks = append(locks, r.URL.RawQuery)
		case r.URL.Path == "/library/metadata/10/posters" && r.Method == "POST":
			plexSends++
			n++
			thumb, own = "/library/metadata/10/thumb/"+strconv.Itoa(n), true
		case r.URL.Path == "/library/metadata/10/posters":
			fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"upload://posters/x","selected":%v},{"ratingKey":"metadata://posters/y","selected":%v}]}}`, own, !own)
		case r.URL.Path == "/library/metadata/10":
			fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","librarySectionID":1,"thumb":%q}]}}`, thumb)
		case r.URL.Path == "/photo/:/transcode":
			_, _ = io.WriteString(w, "Plex's resized copy of "+r.URL.Query().Get("url"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer plexSrv.Close()
	plexCopy := func() string { return hubArtName([]byte("Plex's resized copy of " + thumb)) }

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", "")}
	a.plex.bad = ""
	a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
	a.st.setLayout(layout{})
	ctx := context.Background()
	alien := title{ID: 1, Kind: "movie", Name: "Alien", TMDB: 348}
	check := func(step string, wantHub, wantPlex, wantLocks int) {
		t.Helper()
		a.qcache = map[int64]qEntry{}
		_ = a.plex.load(ctx, true) // a real check comes after Plex's list was read again
		if _, err := a.syncOne(ctx, alien, false); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if hubSends != wantHub || plexSends != wantPlex || len(locks) != wantLocks {
			t.Fatalf("%s: %d sent to HolyArrs (want %d), %d to Plex (want %d), %d locks (want %d)", step, hubSends, wantHub, plexSends, wantPlex, len(locks), wantLocks)
		}
	}

	a.st.change(func(s *saved) { s.Choices["1"] = choice{Poster: "picked.jpg"} })
	check("first send", 1, 1, 1)
	if locks[0] != "id=10&thumb.locked=1&type=1" {
		t.Fatalf("the lock: %q", locks[0])
	}
	if c := a.st.chosen(1); c.PlexMark != thumb || c.Hub != names["1"] {
		t.Fatalf("not written down: %+v", c)
	}
	check("nothing changed", 1, 1, 1)

	// "Keep pictures the same" on: HolyArrs shows Plex's copy of the same poster.
	names["1"] = plexCopy()
	check("HolyArrs shows Plex's copy", 1, 1, 1)
	if a.st.chosen(1).Hub != plexCopy() {
		t.Fatal("the copy's name was not learnt")
	}
	check("the copy is known now", 1, 1, 1)

	// HolyArrs' own refresh puts TMDB's poster back: only HolyArrs gets it again.
	names["1"] = "0123456789abcdef0123456789abcdef"
	check("HolyArrs refreshed it", 2, 1, 1)

	// Plex's own refresh swaps the poster: Plex gets it again, locked.
	thumb, own = "/library/metadata/10/thumb/99", false
	check("Plex swapped it", 2, 2, 2)
	if a.st.chosen(1).PlexMark != thumb || !own {
		t.Fatalf("Plex's new address was not kept: %+v", a.st.chosen(1))
	}
	check("settled", 2, 2, 2)

	// Plex gives the same uploaded poster a new address: nothing is sent.
	thumb = "/library/metadata/10/thumb/100"
	check("a new address for the same poster", 2, 2, 2)
	if a.st.chosen(1).PlexMark != thumb {
		t.Fatal("the new address was not kept")
	}

	// A poster sent before pictures were locked: locked once, not sent again.
	a.st.change(func(s *saved) { c := s.Choices["1"]; c.PlexMark = ""; s.Choices["1"] = c })
	check("an older poster gets locked", 2, 2, 3)
	check("and only once", 2, 2, 3)
}

// HolyArrs puts its own poster back when it refreshes a title. The name it
// shows the poster under gives that away, and the poster goes back to
// HolyArrs alone; Plex, which HolyArrs' refresh doesn't touch, is left be.
func TestHolyArrsSwapNoticed(t *testing.T) {
	for _, badges := range []bool{false, true} {
		var hubSends, plexSends int
		names := map[string]string{} // title id -> the poster name HolyArrs shows
		expose := true               // whether HolyArrs' details say it
		hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/artwork"):
				var b struct {
					ID    int64  `json:"title_id"`
					Kind  string `json:"kind"`
					Image string `json:"image"`
				}
				_ = json.NewDecoder(r.Body).Decode(&b)
				pic, _ := base64.StdEncoding.DecodeString(b.Image)
				if b.Kind == "poster" {
					names[strconv.FormatInt(b.ID, 10)] = hubArtName(pic)
					hubSends++
				}
				_, _ = io.WriteString(w, `{}`)
			case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/titles/") && !strings.Contains(r.URL.Path[15:], "/"):
				id := r.URL.Path[15:]
				if expose {
					fmt.Fprintf(w, `{"id":%s,"kind":"movie","artwork":["poster:%s.jpg"],"files":[{"resolution":1080}]}`, id, names[id])
				} else {
					fmt.Fprintf(w, `{"id":%s,"kind":"movie","files":[{"resolution":1080}]}`, id)
				}
			default:
				_, _ = io.WriteString(w, `{}`)
			}
		}))
		plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/library/sections":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"}]}}`)
			case r.URL.Path == "/library/sections/1/all":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"tmdb://348"}]},{"ratingKey":"11","type":"movie","Guid":[{"id":"tmdb://949"}]}]}}`)
			case r.Method == "POST" || r.Method == "PUT":
				plexSends++
			default:
				w.WriteHeader(404)
			}
		}))
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: context.Background(),
			pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", "")}
		a.plex.bad = ""
		a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
		if badges {
			a.st.setLayout(defaultLayout())
		} else {
			a.st.setLayout(layout{})
		}
		ctx := context.Background()
		check := func(step string, wantHub, wantPlex int) {
			t.Helper()
			a.qcache = map[int64]qEntry{} // a real check comes long after the last one
			if hubSends != wantHub || plexSends != wantPlex {
				t.Fatalf("badges %v, %s: %d sent to HolyArrs (want %d), %d to Plex (want %d)", badges, step, hubSends, wantHub, plexSends, wantPlex)
			}
		}
		alien := title{ID: 1, Kind: "movie", Name: "Alien", TMDB: 348}
		a.st.change(func(s *saved) { s.Choices["1"] = choice{Poster: "picked.jpg"} })
		if _, err := a.syncOne(ctx, alien, false); err != nil {
			t.Fatal(err)
		}
		check("first send", 1, 1)
		if c := a.st.chosen(1); c.Hub == "" || c.Hub != names["1"] {
			t.Fatalf("badges %v: the name HolyArrs gave the poster was not kept: %+v, HolyArrs has %q", badges, c, names["1"])
		}
		a.qcache = map[int64]qEntry{}
		_, _ = a.syncOne(ctx, alien, false)
		check("nothing changed", 1, 1)
		// HolyArrs refreshes the title and puts TMDB's poster back.
		names["1"] = "0123456789abcdef0123456789abcdef"
		_, _ = a.syncOne(ctx, alien, false)
		check("HolyArrs swapped it", 2, 1)
		if a.st.chosen(1).Hub != names["1"] || names["1"] == "0123456789abcdef0123456789abcdef" {
			t.Fatalf("badges %v: after sending it again HolyArrs should have it", badges)
		}
		_, _ = a.syncOne(ctx, alien, false)
		check("settled again", 2, 1)
		// A poster sent before the name was kept goes once more to learn it.
		a.st.change(func(s *saved) { c := s.Choices["1"]; c.Hub = ""; s.Choices["1"] = c })
		_, _ = a.syncOne(ctx, alien, false)
		check("learning the name", 3, 1)
		_, _ = a.syncOne(ctx, alien, false)
		check("name learnt", 3, 1)
		// When HolyArrs' details don't name the poster, nothing is compared and
		// nothing goes round in circles.
		expose = false
		heat := title{ID: 2, Kind: "movie", Name: "Heat", TMDB: 949}
		a.st.change(func(s *saved) { s.Choices["2"] = choice{Poster: "picked2.jpg"} })
		_, _ = a.syncOne(ctx, heat, false)
		check("a title HolyArrs doesn't name", 4, 2)
		if h := a.st.chosen(2).Hub; h != "-" {
			t.Fatalf("badges %v: Hub should say HolyArrs doesn't tell, got %q", badges, h)
		}
		for i := 0; i < 2; i++ {
			_, _ = a.syncOne(ctx, heat, false)
			_, _ = a.syncOne(ctx, alien, false)
		}
		check("no names to compare", 4, 2)
		hubSrv.Close()
		plexSrv.Close()
	}
}

// A title in Plex twice (an HD and a 4K library): both copies get the poster,
// both are locked, and HolyArrs showing either copy's picture is accepted.
// Before, only one copy was sent to, and HolyArrs, which takes the first,
// could show the other's poster.
func TestPlexCopies(t *testing.T) {
	var hubSends int
	names := map[string]string{}
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/artwork"):
			var b struct {
				ID    int64  `json:"title_id"`
				Kind  string `json:"kind"`
				Image string `json:"image"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			pic, _ := base64.StdEncoding.DecodeString(b.Image)
			if b.Kind == "poster" {
				names[strconv.FormatInt(b.ID, 10)] = hubArtName(pic)
				hubSends++
			}
			_, _ = io.WriteString(w, `{}`)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/titles/") && !strings.Contains(r.URL.Path[15:], "/"):
			id := r.URL.Path[15:]
			fmt.Fprintf(w, `{"id":%s,"kind":"movie","artwork":["poster:%s.jpg"],"files":[{"resolution":1080}]}`, id, names[id])
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer hubSrv.Close()
	// Item 10 (library 1, HD) and item 20 (library 2, 4K) are the same movie.
	type item struct {
		sec   string
		thumb string
		own   bool // the poster in use was uploaded
		n     int
		res   string // its file's resolution, as Plex writes it
		pic   string // the name of the last picture uploaded to it
	}
	items := map[string]*item{"10": {sec: "1", thumb: "/library/metadata/10/thumb/0", res: "4k"}, "20": {sec: "2", thumb: "/library/metadata/20/thumb/0", res: "1080"}}
	var sent, locks []string
	refuse := "" // an item Plex refuses to answer about
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/library/metadata/"), "/")
		switch {
		case refuse != "" && strings.HasPrefix(r.URL.Path, "/library/metadata/"+refuse):
			w.WriteHeader(403)
			_, _ = io.WriteString(w, "<html><body><h1>403 Forbidden</h1></body></html>")
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Movies"},{"key":"2","type":"movie","title":"Movies 4K"}]}}`)
		case r.Method == "PUT":
			locks = append(locks, r.URL.Path+"?"+r.URL.RawQuery)
		case strings.HasPrefix(r.URL.Path, "/library/sections/") && strings.HasSuffix(r.URL.Path, "/all"):
			k := map[string]string{"/library/sections/1/all": "10", "/library/sections/2/all": "20"}[r.URL.Path]
			fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":%q,"type":"movie","thumb":%q,"Guid":[{"id":"tmdb://348"}]}]}}`, k, items[k].thumb)
		case r.URL.Path == "/photo/:/transcode":
			_, _ = io.WriteString(w, "Plex's copy of "+r.URL.Query().Get("url"))
		case len(parts) >= 1 && items[parts[0]] != nil:
			it := items[parts[0]]
			switch {
			case len(parts) == 2 && r.Method == "POST":
				b, _ := io.ReadAll(r.Body)
				it.pic = hubArtName(b)
				sent = append(sent, parts[0])
				it.n++
				it.thumb, it.own = "/library/metadata/"+parts[0]+"/thumb/"+strconv.Itoa(it.n), true
			case len(parts) == 2:
				fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"upload://posters/x","selected":%v},{"ratingKey":"metadata://posters/y","selected":%v}]}}`, it.own, !it.own)
			default:
				fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[{"ratingKey":%q,"type":"movie","librarySectionID":%s,"thumb":%q,"Media":[{"videoResolution":%q}]}]}}`, parts[0], it.sec, it.thumb, it.res)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer plexSrv.Close()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", "")}
	a.plex.bad = ""
	a.tmdb.c = &http.Client{Transport: filePictures{}}
	a.st.setLayout(layout{})
	ctx := context.Background()
	alien := title{ID: 1, Kind: "movie", Name: "Alien", TMDB: 348}
	check := func(step string, wantHub int, wantSent, wantLocks string) {
		t.Helper()
		a.qcache = map[int64]qEntry{}
		_ = a.plex.load(ctx, true)
		if _, err := a.syncOne(ctx, alien, false); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if hubSends != wantHub || strings.Join(sent, ",") != wantSent || fmt.Sprint(len(locks)) != wantLocks {
			t.Fatalf("%s: %d to HolyArrs (want %d), sent to Plex items %v (want %s), %d locks (want %s)", step, hubSends, wantHub, sent, wantSent, len(locks), wantLocks)
		}
	}
	if k, _ := a.plex.find(ctx, alien); k != "10" {
		t.Fatalf("the first copy should be the one found, got %q", k)
	}

	// A new pick goes to both copies, each locked in its own library.
	a.st.change(func(s *saved) { s.Choices["1"] = choice{Poster: "picked.jpg"} })
	check("first send", 1, "10,20", "2")
	if fmt.Sprint(locks) != "[/library/sections/1/all?id=10&thumb.locked=1&type=1 /library/sections/2/all?id=20&thumb.locked=1&type=1]" {
		t.Fatalf("locks: %v", locks)
	}
	if m := a.st.chosen(1).PlexMark; m != items["10"].thumb+" "+items["20"].thumb {
		t.Fatalf("marks: %q", m)
	}
	check("nothing changed", 1, "10,20", "2")
	// HolyArrs shows its copy of the second item's poster: accepted.
	names["1"] = hubArtName([]byte("Plex's copy of " + items["20"].thumb))
	check("HolyArrs shows the 4K copy's picture", 1, "10,20", "2")
	if a.st.chosen(1).Hub != names["1"] {
		t.Fatal("the copy's name was not learnt")
	}

	// As left by the version before this one: Postarr's poster on the last
	// copy only, its address kept; the first copy still has Plex's own.
	sent, locks = nil, nil
	items["10"].own, items["10"].thumb = false, "/library/metadata/10/thumb/77"
	a.st.change(func(s *saved) { c := s.Choices["1"]; c.PlexMark = items["20"].thumb; s.Choices["1"] = c })
	check("the copy that never had it", 1, "10,20", "2")
	check("settled", 1, "10,20", "2")

	// With no record of which copies have it, the uploaded posters on them
	// can't be trusted to be this one, so every copy gets it again. Plex
	// refusing one copy: said in the log with Plex's own words, and that copy
	// (with the rest) is tried again at the next check.
	sent, locks = nil, nil
	a.st.change(func(s *saved) { c := s.Choices["1"]; c.PlexMark = ""; s.Choices["1"] = c })
	refuse = "20"
	check("Plex refuses item 20", 1, "10", "1")
	if c := a.st.chosen(1); c.PlexMark != "" || c.PlexSig != "" {
		t.Fatalf("Plex counted as having it though one copy was refused: %+v", c)
	}
	refuse = ""
	check("Plex answers again", 1, "10,10,20", "3")
	if m := a.st.chosen(1).PlexMark; m != items["10"].thumb+" "+items["20"].thumb {
		t.Fatalf("marks after: %q", m)
	}
	// With a resolution badge, each copy is drawn with its own file: the 4K
	// copy and the HD copy get different pictures, HolyArrs the title's best.
	sent, locks = nil, nil
	a.st.setLayout(layout{Resolution: badgeCfg{On: true, X: 0.04, Y: 0.05}})
	check("badges on", 2, "10,20", "2")
	if items["10"].pic == items["20"].pic || items["10"].pic == "" {
		t.Fatal("both copies got the same picture, though their files differ")
	}
	c := a.st.chosen(1)
	if !strings.Contains(c.PlexSig, "+") || c.PlexSig == c.Sig {
		t.Fatalf("what Plex has should name each copy: %q (HolyArrs %q)", c.PlexSig, c.Sig)
	}
	check("badges settled", 2, "10,20", "2")
	// HolyArrs showing the HD copy's picture is accepted.
	names["1"] = hubArtName([]byte("Plex's copy of " + items["20"].thumb))
	check("HolyArrs shows the HD copy", 2, "10,20", "2")
	// The HD copy is replaced by a 4K file: it alone is drawn again.
	items["20"].res = "4k"
	check("a copy's file changed", 2, "10,20,20", "3")
	if items["10"].pic != items["20"].pic {
		t.Fatal("two 4K copies should now have the same picture")
	}
	// Badges off again: a new picture everywhere, the same on every copy.
	a.st.setLayout(layout{})
	check("badges off", 3, "10,20,20,10,20", "5")
	if items["10"].pic != items["20"].pic {
		t.Fatal("with no badges every copy should have the same picture")
	}

	// Plex only: one version gets a poster of its own. Only that copy in
	// Plex changes; HolyArrs keeps the title's poster.
	sent, locks = nil, nil
	if err := a.drawVersion(ctx, alien, "20", "ownfourk.jpg"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "20" || hubSends != 3 || items["10"].pic == items["20"].pic {
		t.Fatalf("a version's own poster: sent %v, %d to HolyArrs", sent, hubSends)
	}
	if c := a.st.chosen(1); c.PlexOwn["20"] != "ownfourk.jpg" || c.Poster != "picked.jpg" {
		t.Fatalf("not written down: %+v", c)
	}
	check("own poster settled", 3, "20", "1")
	vs := a.plexVersions(ctx, alien, a.st.chosen(1))
	if fmt.Sprint(vs) != "[map[art:poster label:All versions] map[art:v10 label:Movies own:false] map[art:v20 label:Movies 4K own:true]]" {
		t.Fatalf("the version choice: %v", vs)
	}
	// A new poster for the title goes to HolyArrs and the HD copy; the 4K
	// copy keeps its own.
	own := items["20"].pic
	if _, err := a.draw(ctx, alien, "poster", "picked2.jpg", false, true); err != nil {
		t.Fatal(err)
	}
	if hubSends != 4 || items["20"].pic != own || a.st.chosen(1).PlexOwn["20"] != "ownfourk.jpg" {
		t.Fatalf("a new title poster: %d to HolyArrs, 4K copy changed %v", hubSends, items["20"].pic != own)
	}
	check("new title poster settled", 4, strings.Join(sent, ","), fmt.Sprint(len(locks)))
	// "Same as the others": the 4K copy gets the title's poster back.
	sent = nil
	if err := a.drawVersion(ctx, alien, "20", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "20" || items["10"].pic != items["20"].pic || a.st.chosen(1).PlexOwn != nil {
		t.Fatalf("back to the title's poster: sent %v, same %v, own %v", sent, items["10"].pic == items["20"].pic, a.st.chosen(1).PlexOwn)
	}
	if err := a.drawVersion(ctx, alien, "99", "x.jpg"); err == nil {
		t.Fatal("a version Plex hasn't got was given a poster")
	}
	if !artOK("v20") || artOK("v") || artOK("vx1") || artOK("v1234567890123") {
		t.Fatal("artOK and versions")
	}

	// Plex can't say what one copy's file is like when the badges change:
	// HolyArrs has the new poster at once, and Plex waits until it can.
	sent = nil
	n := fmt.Sprint(len(locks))
	a.st.setLayout(layout{Resolution: badgeCfg{On: true, X: 0.04, Y: 0.05}})
	refuse = "20"
	check("Plex can't describe a copy", 5, "", n)
	refuse = ""
	check("Plex can again", 5, "10,20", fmt.Sprint(len(locks)+2))

	// The error says which call it was and what Plex said, without tags.
	refuse = "20"
	_, _, err := a.plex.usesUpload(ctx, "20")
	if err == nil || !strings.Contains(err.Error(), "Plex refused GET /library/metadata/20/posters (403: 403 Forbidden)") {
		t.Fatalf("the refusal: %v", err)
	}
	if got := brief([]byte(strings.Repeat("word ", 40))); len(got) > 2+100+5 {
		t.Fatalf("brief is too long: %d", len(got))
	}
}

// A background sent to Jellyfin, which adds it behind the ones it has, is
// moved to the front, where it is the one shown; Emby, which replaces the
// first, is left as it is. The older backgrounds stay.
func TestBackgroundComesFirst(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"jellyfin", "emby"} {
		var got []string
		backs := map[string][]string{"m1": {"/config/metadata/m1/tmdb.jpg", "/media/movies/m1/fanart.jpg"}}
		srv := fakeMBBacks(kind, &got, backs)
		m := newJellyfin(srv.URL, "key")
		if kind == "emby" {
			m = newEmby(srv.URL, "key")
		}
		m.bad = ""
		if err := m.upload(ctx, "m1", "backdrop", []byte("\xff\xd8jpeg")); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		want := "[/config/metadata/m1/backdrop1.jpg /config/metadata/m1/tmdb.jpg /media/movies/m1/fanart.jpg]"
		if kind == "emby" {
			want = "[/config/metadata/m1/backdrop1.jpg /media/movies/m1/fanart.jpg]"
		}
		if fmt.Sprint(backs["m1"]) != want {
			t.Fatalf("%s: backgrounds %v, want %s", kind, backs["m1"], want)
		}
		// A second one goes first too; a poster moves nothing.
		if err := m.upload(ctx, "m1", "backdrop", []byte("\xff\xd8jpeg2")); err != nil {
			t.Fatal(err)
		}
		if backs["m1"][0] != "/config/metadata/m1/backdrop2.jpg" {
			t.Fatalf("%s: the second background is not first: %v", kind, backs["m1"])
		}
		before := fmt.Sprint(backs["m1"])
		if err := m.upload(ctx, "m1", "poster", []byte("\xff\xd8jpeg")); err != nil || fmt.Sprint(backs["m1"]) != before {
			t.Fatalf("%s: a poster changed the backgrounds: %v %v", kind, backs["m1"], err)
		}
		// An item with no backgrounds: the new one is simply there.
		if err := m.upload(ctx, "m2", "backdrop", []byte("\xff\xd8jpeg")); err != nil || len(backs["m2"]) != 1 {
			t.Fatalf("%s: an item with none: %v %v", kind, backs["m2"], err)
		}
		srv.Close()
	}
}

// The connection messages say what to type under Also allow your own server,
// taken from the address in the settings, and where that box is.
func TestAllowHint(t *testing.T) {
	for _, c := range []struct{ base, example, want string }{
		{"http://host.docker.internal:32400", "plex:32400", "type host.docker.internal:32400 ("},
		{"http://jellyfin:8096", "jellyfin:8096", "type jellyfin:8096 ("},
		{"http://192.168.1.10:8097", "emby:8096", "type emby:8096 ("}, // numbers are never allowed: the example instead
		{"", "plex:32400", "type plex:32400 ("},
		{"http://nas.local", "plex:32400", "type nas.local ("}, // a name with a dot may go without a port
		{"http://plex", "plex:32400", "type plex:32400 ("},     // one without needs its port, in both places
		{"http://Plex.", "plex:32400", "change it to http://plex:32400 too"},
		{"https://plex", "plex:32400", "type plex:443 ("},                             // where that address leads
		{"http://localhost:32401", "plex:32400", "type host.docker.internal:32401 ("}, // never allowed
		{"http://localhost:32401", "plex:32400", "change the address in the settings to http://host.docker.internal:32401 too"},
		{"http://localhost", "jellyfin:8096", "type host.docker.internal:8096 ("},
		{"http://user:pw@plex.lan:32400/x", "plex:32400", "type plex.lan:32400 ("},
	} {
		h := allowHint(c.base, c.example)
		if !strings.Contains(h, c.want) || !strings.Contains(h, "without http://") || !strings.Contains(h, "System > Add-ons, Postarr, Your choices") {
			t.Errorf("allowHint(%q) = %q", c.base, h)
		}
	}
	if p := newPlex("http://10.0.0.5:32400", "t"); !strings.Contains(p.bad, "type plex:32400 (") {
		t.Errorf("numbered Plex address: %q", p.bad)
	}
}

// A title picked for before Postarr's list of Plex's titles has it (Plex only
// just added it) still goes to Plex, and the page says so when a media server
// did not get the picture.
func TestPickForNewArrival(t *testing.T) {
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/titles/1" {
			_, _ = io.WriteString(w, `{"id":1,"kind":"movie","name":"Ghost Soldier","ids":{"tmdb":603}}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer hubSrv.Close()
	var mu sync.Mutex
	inPlex, refuse, reads := false, false, 0
	var toPlex, toEmby []string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"}]}}`)
		case r.URL.Path == "/library/sections/1/all" && r.Method == "GET":
			reads++
			if inPlex {
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"tmdb://603"}]}]}}`)
			} else {
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[]}}`)
			}
		case r.Method == "POST" && refuse:
			w.WriteHeader(403)
		case r.Method == "POST":
			toPlex = append(toPlex, r.URL.Path)
		default:
			w.WriteHeader(404)
		}
	}))
	defer plexSrv.Close()
	embySrv := fakeMB("emby", &toEmby)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	emby := newEmby(embySrv.URL, "key")
	emby.bad = ""
	ctx := context.Background()
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: ctx,
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", ""), servers: []server{emby}}
	a.plex.bad = ""
	a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
	a.st.setLayout(layout{})
	age := func(d time.Duration) {
		a.plex.mu.Lock()
		a.plex.read = time.Now().Add(-d)
		a.plex.mu.Unlock()
	}
	pick := func(art, file string) *applyJob {
		t.Helper()
		_, st := a.startJob(1, art, file, false)
		<-st.done
		if st.err != nil {
			t.Fatalf("%s %s: %v", art, file, st.err)
		}
		return st
	}
	if err := a.plex.load(ctx, true); err != nil {
		t.Fatal(err)
	}

	// Plex hasn't got it, and that was only just looked up: not asked again.
	st := pick("poster", "first12345.jpg")
	if reads != 1 || len(toPlex) != 0 || len(toEmby) != 1 {
		t.Fatalf("not in Plex: %d reads, plex %v emby %v", reads, toPlex, toEmby)
	}
	if want := "Not sent to Plex: it doesn't have this title yet. Pick it again later to send it."; st.missed != want {
		t.Fatalf("missed = %q, want %q", st.missed, want)
	}
	if v := a.after(ctx, st, st.File, ""); v["missed"] != st.missed {
		t.Fatalf("the page was not told: %v", v["missed"])
	}
	// In automatic mode a poster is sent later; a background for Plex is not.
	a.st.change(func(s *saved) { s.Auto = true })
	if m := pick("poster", "first12345.jpg").missed; !strings.HasSuffix(m, "Automatic mode sends it at a later check.") {
		t.Fatalf("poster, automatic: %q", m)
	}
	if m := pick("backdrop", "backdrop12.jpg").missed; !strings.HasPrefix(m, "Not sent to Plex:") || !strings.HasSuffix(m, "Pick it again later to send it.") {
		t.Fatalf("background, automatic: %q", m)
	}

	// Plex adds it; Postarr's list is a few minutes old, so not due a new
	// read. The very same poster picked again goes to Plex all the same.
	mu.Lock()
	inPlex = true
	mu.Unlock()
	age(5 * time.Minute)
	st = pick("poster", "first12345.jpg")
	if fmt.Sprint(toPlex) != "[/library/metadata/10/posters]" || st.missed != "" || reads != 2 {
		t.Fatalf("new in Plex: sent %v, missed %q, %d reads", toPlex, st.missed, reads)
	}
	// Known to be there: the list is not read again for each pick.
	age(5 * time.Minute)
	if pick("poster", "second1234.jpg"); reads != 2 || len(toPlex) != 2 {
		t.Fatalf("already known: %d reads, plex %v", reads, toPlex)
	}

	// Plex refuses, and Emby is switched off: each is named.
	mu.Lock()
	refuse = true
	mu.Unlock()
	embySrv.Close()
	m := pick("poster", "third12345.jpg").missed
	if !strings.Contains(m, "Not sent to Plex: it did not take the picture") || !strings.Contains(m, "Not sent to Emby: it did not take the picture") {
		t.Fatalf("both failing: %q", m)
	}
	off := newEmby(embySrv.URL, "key")
	off.bad = ""
	a.servers = []server{off}
	if m := pick("poster", "third12345.jpg").missed; !strings.Contains(m, "Not sent to Emby: it could not be asked. Check that it is running") {
		t.Fatalf("Emby off from the start: %q", m)
	}
	if err := a.plex.do(ctx, http.MethodPost, "/x", nil, "", nil); err == nil || !strings.HasPrefix(err.Error(), "Plex refused POST /x (403)") || strings.Contains(err.Error(), "check that it is running") {
		t.Fatalf("a refusal by Plex itself, which is running: %v", err)
	}
}

// slowServer takes every call and, while hang says so, never answers.
func slowServer(t *testing.T, hang func(*http.Request) bool, answer http.HandlerFunc) *httptest.Server {
	t.Helper()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if hang(r) {
			select {
			case <-stop:
			case <-r.Context().Done():
			}
			return
		}
		answer(w, r)
	}))
	t.Cleanup(func() { close(stop); srv.Close() })
	return srv
}

// A media server that takes the call but never answers, or that refuses, does
// not keep a picked picture from HolyArrs or from the other servers, and the
// page names each one that went without, with the right reason.
func TestPickWithTroubledServers(t *testing.T) {
	was := [4]time.Duration{listTime, askTime, sendTime, saveTime}
	listTime, askTime, sendTime, saveTime = 400*time.Millisecond, 300*time.Millisecond, 400*time.Millisecond, 5*time.Second
	defer func() { listTime, askTime, sendTime, saveTime = was[0], was[1], was[2], was[3] }()

	var mu sync.Mutex
	toHub := 0
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/titles/1" && r.Method == "GET":
			_, _ = io.WriteString(w, `{"id":1,"kind":"movie","name":"Film","ids":{"tmdb":603}}`)
		case r.URL.Path == "/api/v1/titles/2" && r.Method == "GET":
			_, _ = io.WriteString(w, `{"id":2,"kind":"show","name":"Show","ids":{"tmdb":603}}`)
		case r.URL.Path == "/api/v1/titles/3" && r.Method == "GET":
			_, _ = io.WriteString(w, `{"id":3,"kind":"movie","name":"New","ids":{"tmdb":999}}`)
		default:
			if r.Method != "GET" {
				mu.Lock()
				toHub++
				mu.Unlock()
			}
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer hubSrv.Close()

	// mode is how Plex behaves: "" well, "off" silent to everything,
	// "stuck" silent to pictures, "refuse" refusing pictures.
	mode := ""
	is := func(m string) bool { mu.Lock(); defer mu.Unlock(); return mode == m }
	set := func(m string) { mu.Lock(); mode = m; mu.Unlock() }
	var toPlex, toEmby []string
	plexSrv := slowServer(t, func(r *http.Request) bool { return is("off") || is("stuck") && r.Method == "POST" },
		func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/library/sections":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"}]}}`)
			case r.URL.Path == "/library/sections/1/all":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"tmdb://603"}]}]}}`)
			case r.URL.Path == "/library/sections/2/all":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"20","type":"show","Guid":[{"id":"tmdb://603"}]}]}}`)
			case r.URL.Path == "/library/metadata/20/children":
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"21","type":"season","index":1},{"ratingKey":"22","type":"season","index":2}]}}`)
			case r.Method == "POST" && is("refuse"):
				w.WriteHeader(403)
			case r.Method == "POST":
				mu.Lock()
				toPlex = append(toPlex, r.URL.Path)
				mu.Unlock()
			default:
				w.WriteHeader(404)
			}
		})
	silent := slowServer(t, func(*http.Request) bool { return true }, nil)
	embySrv := fakeMB("emby", &toEmby)
	defer embySrv.Close()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// fresh is Postarr just started: no list of any server's titles yet.
	fresh := func(jelly bool) *app {
		dir := t.TempDir()
		emby := newEmby(embySrv.URL, "key")
		emby.bad = ""
		a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(hubSrv.URL, "x"), ctx: ctx,
			pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex(plexSrv.URL, "tok"), more: newExtra("", ""), servers: []server{emby}}
		if jelly {
			j := newJellyfin(silent.URL, "key")
			j.bad = ""
			a.servers = []server{j, emby} // the silent one is asked first
		}
		a.plex.bad = ""
		a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
		a.st.setLayout(layout{})
		mu.Lock()
		toHub, toPlex, toEmby = 0, nil, nil
		mu.Unlock()
		return a
	}
	pick := func(a *app, id int64, art string) *applyJob {
		t.Helper()
		start := time.Now()
		_, st := a.startJob(id, art, "picture123.jpg", false)
		<-st.done
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("%d %s took %v", id, art, d)
		}
		return st
	}
	const again = " Pick it again later to send it."

	// Two servers silent from the start: both are given up on together, and
	// HolyArrs and Emby have the poster.
	a := fresh(true)
	set("off")
	st := pick(a, 1, "poster")
	if st.err != nil || toHub != 1 || len(toEmby) != 1 {
		t.Fatalf("silent servers: err %v, HolyArrs %d, Emby %v", st.err, toHub, toEmby)
	}
	if want := "Not sent to Plex: " + whyLate + ". Not sent to Jellyfin: " + whyLate + "." + again; st.missed != want {
		t.Fatalf("silent servers: missed %q", st.missed)
	}
	// The page after it doesn't wait for them once more.
	start := time.Now()
	if v := a.after(ctx, st, st.File, ""); v["missed"] != st.missed || time.Since(start) > 2*time.Second {
		t.Fatalf("the page took %v, missed %v", time.Since(start), v["missed"])
	}

	// Plex goes silent once its titles are known.
	a = fresh(false)
	set("")
	if err := a.plex.load(ctx, true); err != nil {
		t.Fatal(err)
	}
	set("stuck")
	st = pick(a, 1, "poster")
	if st.err != nil || toHub != 1 || len(toEmby) != 1 || st.missed != "Not sent to Plex: "+whyLate+"."+again {
		t.Fatalf("stuck: err %v, HolyArrs %d, Emby %v, missed %q", st.err, toHub, toEmby, st.missed)
	}
	// It is off by the time a title not on its list is picked for: that is
	// the reason, not that it doesn't have the title.
	a.plex.mu.Lock()
	a.plex.read = time.Now().Add(-time.Minute)
	a.plex.mu.Unlock()
	set("off")
	if st = pick(a, 3, "poster"); st.err != nil || !strings.HasPrefix(st.missed, "Not sent to Plex: "+whyLate) || !strings.Contains(st.missed, "Not sent to Emby: "+whyAbsent) {
		t.Fatalf("off, title not listed: %v %q", st.err, st.missed)
	}

	// Plex refuses a background.
	a = fresh(false)
	set("refuse")
	if st = pick(a, 1, "backdrop"); st.err != nil || len(toEmby) == 0 || st.missed != "Not sent to Plex: "+whyFailed+"."+again {
		t.Fatalf("background: err %v, Emby %v, missed %q", st.err, toEmby, st.missed)
	}

	// Plex refuses a season poster: Emby has it, and it still counts as saved.
	a = fresh(false)
	st = pick(a, 2, "s1")
	if st.err != nil || len(toEmby) != 1 || st.missed != "Not sent to Plex: "+whyFailed+"."+again {
		t.Fatalf("season: err %v, Emby %v, missed %q", st.err, toEmby, st.missed)
	}
	if v := a.after(ctx, st, st.File, ""); v["missed"] != st.missed {
		t.Fatalf("season page: %v", v["missed"])
	}
	// The next check sends it to Plex, and only there.
	set("")
	if n, err := a.syncSeasons(ctx, title{ID: 2, Kind: "show", Name: "Show", TMDB: 603}, false); err != nil || n != 1 || len(toPlex) != 1 || len(toEmby) != 1 {
		t.Fatalf("next check: %d %v, Plex %v, Emby %v", n, err, toPlex, toEmby)
	}
	// Emby hasn't got season 2, and nobody has season 9.
	if st = pick(a, 2, "s2"); st.err != nil || st.missed != "Not sent to Emby: "+whySeason+"."+again {
		t.Fatalf("season 2: %v %q", st.err, st.missed)
	}
	if st = pick(a, 2, "s9"); st.err == nil {
		t.Fatal("a season nobody has was saved")
	}
	// Plex refusing is still an error for the regular checks, but Emby is served.
	a = fresh(false)
	set("refuse")
	a.st.setSeason(2, 1, seasonPick{File: "picture123.jpg", Hand: true})
	if n, err := a.syncSeasons(ctx, title{ID: 2, Kind: "show", Name: "Show", TMDB: 603}, false); err == nil || n != 1 || len(toEmby) != 1 {
		t.Fatalf("check with Plex refusing: %d %v, Emby %v", n, err, toEmby)
	}

	// All well: nothing to report.
	a = fresh(false)
	set("")
	for _, art := range []string{"poster", "backdrop"} {
		if st = pick(a, 1, art); st.err != nil || st.missed != "" {
			t.Fatalf("%s: %v %q", art, st.err, st.missed)
		}
	}
	if st = pick(a, 2, "s1"); st.err != nil || st.missed != "" {
		t.Fatalf("season: %v %q", st.err, st.missed)
	}

	// Two servers go silent while a season poster is saved: Emby has it, and
	// the page after it, like the season's page opened afresh, still lists
	// the seasons and pictures.
	a = fresh(true)
	if err := a.plex.load(ctx, true); err != nil {
		t.Fatal(err)
	}
	set("off")
	a.tmdb.c = &http.Client{Transport: listedPictures{fakePictures{buf.Bytes()}}}
	st = pick(a, 2, "s1")
	if st.err != nil || len(toEmby) != 1 || !strings.Contains(st.missed, "Not sent to Plex: "+whyLate) {
		t.Fatalf("season, silent servers: err %v, Emby %v, missed %q", st.err, toEmby, st.missed)
	}
	askTime = 10 * time.Second // as it really is: longer than a page waits
	for name, page := range map[string]func() map[string]any{
		"after the save": func() map[string]any { return a.after(ctx, st, st.File, "") },
		"opened afresh":  func() map[string]any { return a.pickView(ctx, 2, "s1", "", "", 0) },
	} {
		start := time.Now()
		v := page()
		raw, _ := json.Marshal(v["candidates"])
		pics := strings.Count(string(raw), `"file":`)
		if v["error"] != nil || fmt.Sprint(v["seasons"]) != "[0 1]" || pics != 1 {
			t.Errorf("season page %s: error %v, seasons %v, %d pictures", name, v["error"], v["seasons"], pics)
		}
		if d := time.Since(start); d > 6*time.Second {
			t.Errorf("season page %s took %v", name, d)
		}
	}
}

// listedPictures is TMDB with one picture listed for everything.
type listedPictures struct{ fakePictures }

func (l listedPictures) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, "/images") {
		return l.fakePictures.RoundTrip(r)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"posters":[{"file_path":"/picture123.jpg","width":2000,"height":3000}]}`))}, nil
}

// fakeFull is HolyArrs with its limit of 8 open calls. A list of episodes
// hangs while hang is on and, as in HolyArrs, keeps its place after the
// plugin has given up on it.
type fakeFull struct {
	mu                      sync.Mutex
	open, waits             int
	most, refused, episodes int
	hang, down, noScores    bool
	saves                   []int64
	free                    chan struct{}
}

func (f *fakeFull) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	if f.open >= 8 {
		f.refused++
		f.mu.Unlock()
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":"this plugin has too many calls open; try again when one ends"}`)
		return
	}
	f.open++
	hang, down, noScores := f.hang, f.down, f.noScores
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.open--; f.mu.Unlock() }()
	p := r.URL.Path
	switch {
	case p == "/api/v1/plugin-hooks/pages" && r.Method == "GET", p == "/api/v1/plugin-hooks/events":
		if strings.HasSuffix(p, "pages") {
			f.mu.Lock()
			f.waits++
			f.most = max(f.most, f.waits)
			f.mu.Unlock()
			defer func() { f.mu.Lock(); f.waits--; f.mu.Unlock() }()
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
		}
		w.WriteHeader(204)
	case down:
		w.WriteHeader(503)
	case strings.HasSuffix(p, "/episodes"):
		f.mu.Lock()
		f.episodes++
		f.mu.Unlock()
		if hang {
			<-f.free
			return
		}
		_, _ = io.WriteString(w, `[{"slots":[{"file":{"quality":{"resolution":2160}}}]}]`)
	case strings.HasSuffix(p, "/artwork"):
		var b struct {
			ID int64 `json:"title_id"`
		}
		_ = json.Unmarshal(body, &b)
		f.mu.Lock()
		f.saves = append(f.saves, b.ID)
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{}`)
	case strings.HasPrefix(p, "/api/v1/titles/"):
		id := strings.TrimPrefix(p, "/api/v1/titles/")
		kind, files := "show", ""
		if id == "50" {
			kind, files = "movie", `,"slots":[{"file":{"quality":{"resolution":2160}}}]`
		}
		fmt.Fprintf(w, `{"id":%s,"kind":%q,"name":"T%s","ids":{"tmdb":6%s}%s}`, id, kind, id, id, files)
	case noScores && strings.HasPrefix(p, "/api/v1/extras/"):
		w.WriteHeader(404)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

func (f *fakeFull) set(change func()) { f.mu.Lock(); change(); f.mu.Unlock() }
func (f *fakeFull) saved() int        { f.mu.Lock(); defer f.mu.Unlock(); return len(f.saves) }

// fullApp is a Postarr joined to f, with only the resolution badge on.
func fullApp(t *testing.T, f *fakeFull) *app {
	t.Helper()
	f.free = make(chan struct{})
	srv := httptest.NewServer(f)
	t.Cleanup(func() { close(f.free); srv.Close() })
	was := [3]time.Duration{busyTime, readTime, restTime}
	busyTime, readTime, restTime = 3*time.Second, 150*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { busyTime, readTime, restTime = was[0], was[1], was[2] })
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	a := &app{tmdb: newTMDB("k", ""), jobs: map[string]*applyJob{}, st: openStore(dir), data: dir, hub: newHub(srv.URL, "x"), ctx: ctx,
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: newPlex("", ""), more: newExtra("", "")}
	a.tmdb.c = &http.Client{Transport: fakePictures{buf.Bytes()}}
	lay := layout{}
	lay.Resolution.On = true
	a.st.setLayout(lay)
	return a
}

// A check that gets no answer about a title's files leaves its poster as it
// is, badges and all; one picked by hand is saved whatever happens.
func TestNoAnswerKeepsPoster(t *testing.T) {
	f := &fakeFull{}
	a := fullApp(t, f)
	show := title{ID: 7, Kind: "show", Name: "Show", TMDB: 67}
	film := title{ID: 50, Kind: "movie", Name: "Film", TMDB: 650}
	forget := func() { a.mu.Lock(); a.qcache = map[int64]qEntry{}; a.mu.Unlock() }
	ctx := a.ctx
	for _, x := range []title{show, film} {
		if _, err := a.draw(ctx, x, "poster", "picture123.jpg", false, true); err != nil {
			t.Fatal(err)
		}
	}
	good := map[int64]string{7: a.st.chosen(7).Sig, 50: a.st.chosen(50).Sig}
	if f.saved() != 2 || good[7] == signature("picture123.jpg", quality{}, a.st.layout()) {
		t.Fatalf("the posters should be saved with their badge: %d saved", f.saved())
	}
	unsure := func(step string, x title) {
		t.Helper()
		forget()
		var un *unsureError
		if _, err := a.syncOne(ctx, x, false); !errors.As(err, &un) || un.who != "HolyArrs" {
			t.Fatalf("%s: %v", step, err)
		}
		if f.saved() != 2 || a.st.chosen(x.ID).Sig != good[x.ID] {
			t.Fatalf("%s: the poster was drawn again", step)
		}
	}
	f.set(func() { f.hang = true })
	unsure("the episodes hang", show)
	f.set(func() { f.hang, f.down = false, true })
	unsure("HolyArrs fails", film)

	// By hand: saved at once, though its badge can't be known.
	forget()
	if _, err := a.draw(ctx, show, "poster", "another12345.jpg", false, true); err == nil {
		t.Fatal("HolyArrs is down, so the save itself should fail")
	}
	f.set(func() { f.hang, f.down = true, false })
	time.Sleep(restTime + 50*time.Millisecond)
	forget()
	if _, err := a.draw(ctx, show, "poster", "another12345.jpg", false, true); err != nil || f.saved() != 3 {
		t.Fatalf("a pick by hand: %v, %d saved", err, f.saved())
	}

	// All well again: the badge comes back, and then nothing more is sent.
	f.set(func() { f.hang = false })
	time.Sleep(2*restTime + 50*time.Millisecond)
	for i := 0; i < 2; i++ {
		forget()
		if _, err := a.syncOne(ctx, show, false); err != nil || f.saved() != 4 {
			t.Fatalf("after: %v, %d saved", err, f.saved())
		}
	}
	// "No scores for that title" is an answer: nothing is held back for it.
	f.set(func() { f.noScores = true })
	forget()
	if _, err := a.syncOne(ctx, film, false); err != nil || f.saved() != 4 {
		t.Fatalf("no scores: %v, %d saved", err, f.saved())
	}
}

// Hung lists of episodes don't use up HolyArrs' places: they are left alone
// after the first, and a poster can still be saved with the page waiting.
func TestHungEpisodesLeaveRoom(t *testing.T) {
	f := &fakeFull{hang: true}
	a := fullApp(t, f)
	restTime = time.Minute
	var wg sync.WaitGroup
	ctx, stop := context.WithCancel(a.ctx)
	defer func() { stop(); wg.Wait() }()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.servePages(ctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); a.listen(ctx) }()
	for id := int64(1); id <= 12; id++ {
		if q := a.hub.qualityOf(ctx, title{ID: id, Kind: "show", TMDB: 60 + id}); q.unsure != "HolyArrs" {
			t.Fatalf("show %d: %q", id, q.unsure)
		}
	}
	if err := a.hub.setArtwork(ctx, 1, "poster", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.episodes != 1 || f.refused != 0 || f.most != 2 {
		t.Fatalf("%d lists asked for (want 1), %d calls refused (want 0), %d page waits at once (want 2)", f.episodes, f.refused, f.most)
	}
}

// A call HolyArrs has no place for is made again until there is one.
func TestBusyHolyArrs(t *testing.T) {
	f := &fakeFull{open: 8}
	a := fullApp(t, f)
	go func() { time.Sleep(600 * time.Millisecond); f.set(func() { f.open = 0 }) }()
	if err := a.hub.setArtwork(a.ctx, 1, "poster", []byte("x")); err != nil || f.saved() != 1 {
		t.Fatalf("%v, %d saved", err, f.saved())
	}
	// With no place ever, it ends with HolyArrs' own words, in good time.
	f.set(func() { f.open = 8 })
	busyTime = 700 * time.Millisecond
	start := time.Now()
	if err := a.hub.setArtwork(a.ctx, 1, "poster", []byte("x")); hubStatus(err) != 429 || time.Since(start) > 2*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
	if n := a.hub.short.Load(); n != 0 {
		t.Fatalf("%d calls still counted as waiting", n)
	}
}

// HolyArrs answers for a server it can't connect to with a bare 403. Plex
// being away for a moment is waited out; a real refusal from Plex is not.
func TestPlexAway(t *testing.T) {
	was := awayWaits
	awayWaits = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	defer func() { awayWaits = was }()

	var mu sync.Mutex
	away, tries, own, got := 0, 0, false, ""
	set := func(n int, no bool) { mu.Lock(); away, tries, own, got = n, 0, no, ""; mu.Unlock() }
	tried := func() int { mu.Lock(); defer mu.Unlock(); return tries }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		tries++
		if tries <= away {
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			_ = c.Close()
			return
		}
		if own {
			w.WriteHeader(403)
			return
		}
		got = string(b)
		_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"21","type":"season","index":1}]}}`)
	}))
	defer srv.Close()
	p, ctx := newPlex(srv.URL, "tok"), context.Background()
	p.bad = ""
	list := func(ctx context.Context) error {
		ss, err := p.seasons(ctx, "20")
		if err == nil && ss[1] != "21" {
			t.Fatalf("seasons %v", ss)
		}
		return err
	}

	// Away for a moment, once or twice: nobody notices, and a picture that is
	// sent again is whole.
	for n := 1; n <= 2; n++ {
		set(n, false)
		if err := list(ctx); err != nil || tried() != n+1 {
			t.Fatalf("away %d times: %v after %d tries", n, err, tried())
		}
	}
	set(1, false)
	if err := p.do(ctx, http.MethodPost, "/library/metadata/21/posters", []byte("picture"), "image/jpeg", nil); err != nil || got != "picture" {
		t.Fatalf("sending: %v, Plex got %q", err, got)
	}

	// Away for good: said in plain words, and only the first call waits for it.
	set(1000, false)
	err := list(ctx)
	if err == nil || !strings.HasPrefix(err.Error(), "could not connect to Plex for GET /library/metadata/20/children;") || strings.Contains(err.Error(), "refused") || tried() != 3 {
		t.Fatalf("away: %v after %d tries", err, tried())
	}
	if !strings.Contains(err.Error(), "check that it is running") || !strings.Contains(err.Error(), "Also allow your own server") {
		t.Fatalf("away, without what to do: %v", err)
	}
	if !plexSilent(err) {
		t.Fatal("being away was taken for an answer")
	}
	set(1000, false)
	if err := list(ctx); err == nil || tried() != 1 {
		t.Fatalf("still away: %v after %d tries", err, tried())
	}
	// Back again, and the next time it is away is waited out once more.
	set(0, false)
	if err := list(ctx); err != nil {
		t.Fatal(err)
	}
	set(1, false)
	if err := list(ctx); err != nil || tried() != 2 {
		t.Fatalf("away again: %v after %d tries", err, tried())
	}

	// A page with no time left doesn't wait, and that is not held against Plex.
	set(1, false)
	short, stop := context.WithTimeout(ctx, 15*time.Millisecond)
	if err := list(short); err == nil || tried() != 1 {
		t.Fatalf("no time: %v after %d tries", err, tried())
	}
	stop()
	set(1, false)
	if err := list(ctx); err != nil {
		t.Fatalf("after a page without time: %v", err)
	}

	// With an https address HolyArrs refuses the tunnel to Plex instead.
	asked := 0
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked++
		mu.Unlock()
		w.WriteHeader(403)
	}))
	defer gate.Close()
	through, _ := url.Parse(gate.URL)
	safe := newPlex("https://plex.test:32400", "tok")
	safe.c.Transport.(*http.Transport).Proxy = http.ProxyURL(through)
	if _, err := safe.seasons(ctx, "20"); err == nil || !strings.HasPrefix(err.Error(), "could not connect to Plex for GET ") || asked != 3 {
		t.Fatalf("https: %v after %d tries", err, asked)
	}

	// Plex's own no is an answer, not tried again.
	set(0, true)
	if err := list(ctx); err == nil || !strings.HasPrefix(err.Error(), "Plex refused GET ") || tried() != 1 {
		t.Fatalf("refused: %v after %d tries", err, tried())
	}
}

// Someone leaving a page before it is there is not reported; a page that took
// too long, and any other failure, is.
func TestPageLeft(t *testing.T) {
	was := pageTime
	defer func() { pageTime = was; log.SetOutput(os.Stderr) }()
	for _, c := range []struct {
		name, answer string
		status       int
		limit        time.Duration
		want         string
	}{
		{"left", `{"error":"no such job waiting"}`, 404, time.Minute, ""},
		{"too slow", `{"error":"no such job waiting"}`, 404, 0, "too late for HolyArrs"},
		{"another 404", `{"error":"not found"}`, 404, time.Minute, "could not answer a page request"},
		{"broken", `{"error":"oops"}`, 500, time.Minute, "could not answer a page request"},
	} {
		pageTime = c.limit
		ctx, stop := context.WithCancel(context.Background())
		given := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.answer)
			case !given:
				given = true
				_, _ = io.WriteString(w, `{"id":"j1","op":"file","payload":{"path":"choose.html"}}`)
			default: // it came back for more, so the answer has been dealt with
				stop()
				w.WriteHeader(204)
			}
		}))
		var out bytes.Buffer
		log.SetOutput(&out)
		(&app{hub: newHub(srv.URL, "x")}).servePages(ctx)
		srv.Close()
		if !given || (c.want == "") != (out.Len() == 0) || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: logged %q, want %q", c.name, out.String(), c.want)
		}
	}
}

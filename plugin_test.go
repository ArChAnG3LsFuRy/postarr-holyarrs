package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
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
	out, err := addBadges(in.Bytes(), sampleQuality, l)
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
	same, _ := addBadges(in.Bytes(), quality{}, l)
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
	out, err := addBadges(in.Bytes(), quality{}, defaultLayout())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(out))
	if cfg.Width != 2000 || cfg.Height != 3000 {
		t.Fatalf("an oversized picture came back %dx%d", cfg.Width, cfg.Height)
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
		case r.URL.Path == "/library/sections":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"},{"key":"3","type":"artist"}]}}`))
		case r.URL.Path == "/library/sections/1/all":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"10","type":"movie","Guid":[{"id":"imdb://tt1"},{"id":"tmdb://603"}]}]}}`))
		case r.URL.Path == "/library/sections/2/all":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"20","type":"show","Guid":[{"id":"tmdb://603"}]}]}}`))
		case r.URL.Path == "/library/metadata/20/children":
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"21","type":"season","index":1},{"ratingKey":"22","type":"season","index":0}]}}`))
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			got = append(got, r.URL.Path+" "+r.Header.Get("Content-Type")+" "+strconv.Itoa(len(b)))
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
	if err := p.upload(ctx, "10", "poster", []byte("\xff\xd8jpeg")); err != nil {
		t.Fatal(err)
	}
	if err := p.upload(ctx, "21", "backdrop", []byte("\x89PNGdata")); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "/library/metadata/10/posters image/jpeg 6" || got[1] != "/library/metadata/21/arts image/png 8" {
		t.Fatalf("uploads: %v", got)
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
		"hdr", "streaming", "network", "studio", "trending", "popular", "oscar_winner", "oscar_nominee", "emmy_winner"} {
		if !got[want] {
			t.Errorf("no %s badge", want)
		}
	}
	// Words alone must draw too.
	im := image.NewRGBA(image.Rect(0, 0, 600, 900))
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, im, nil)
	if _, err := addBadges(buf.Bytes(), sampleQuality, all); err != nil {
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

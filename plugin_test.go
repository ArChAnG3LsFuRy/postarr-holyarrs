package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
		"hdr", "streaming", "network", "studio", "trending", "popular", "oscar_winner", "oscar_nominee", "emmy_winner", "imdb_top250"} {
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
	c := cleanAutoCfg(autoCfg{Sets: map[string]setCfg{"content.genre": {On: true, Min: 9999}, "nonsense": {On: true}},
		Lists: []listCfg{{Name: " A ", Ref: "12"}, {Name: "", Ref: "13"}, {Name: "B", Ref: "http://evil/x"}}})
	if len(c.Sets) != 1 || c.Sets["content.genre"].Min != 500 || len(c.Lists) != 1 || c.Lists[0].Ref != "mdblist:12" || c.Lists[0].Name != "A" {
		t.Errorf("choices not cleaned: %+v", c)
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

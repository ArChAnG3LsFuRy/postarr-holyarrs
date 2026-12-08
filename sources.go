package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// extra finds pictures on FanArt.tv and TheTVDB, beside TMDB. Each is used
// only when the owner gave its key.
type extra struct {
	fanKey  string
	tvdbKey string
	c       *http.Client

	mu     sync.Mutex
	token  string // TheTVDB sign-in, good for weeks
	gotAt  time.Time
	tvdbOf map[int64]int64 // a show's TMDB id -> its TheTVDB id
}

func newExtra(fanKey, tvdbKey string) *extra {
	return &extra{fanKey: strings.TrimSpace(fanKey), tvdbKey: strings.TrimSpace(tvdbKey),
		c: &http.Client{Timeout: 20 * time.Second}, tvdbOf: map[int64]int64{}}
}

// The only places a picture that is not TMDB's may come from.
var pictureHosts = map[string]string{"assets.fanart.tv": "fa", "artworks.thetvdb.com": "tv"}

// picID is the short name a picture goes by in a page address. A TMDB file
// name is used as it is; any other picture gets one made from its address.
func picID(ref string) string {
	if ref == "" || ref == "-" || tmdbFile.MatchString(ref) {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil || pictureHosts[u.Hostname()] == "" {
		return ""
	}
	sum := sha1.Sum([]byte(ref))
	return pictureHosts[u.Hostname()] + "-" + hex.EncodeToString(sum[:8])
}

var extraID = regexp.MustCompile(`^(fa|tv)-[0-9a-f]{16}$`)

func picOK(id string) bool { return tmdbFile.MatchString(id) || extraID.MatchString(id) }

// remember keeps the pictures just listed, so a page can name one by its short name.
func (a *app) remember(cs []candidate) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pics == nil || len(a.pics) > 5000 {
		a.pics = map[string]candidate{}
	}
	for _, c := range cs {
		if c.URL != "" {
			a.pics[c.File] = c
		}
	}
}

// resolve turns a short name back into what the picture is fetched by.
func (a *app) resolve(id string) (string, bool) {
	if tmdbFile.MatchString(id) {
		return id, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.pics[id]
	return c.URL, ok && c.URL != ""
}

// download gets a picture from one of the allowed places.
func (x *extra) download(ctx context.Context, ref string, limit int64) ([]byte, error) {
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "https" || pictureHosts[u.Hostname()] == "" {
		return nil, errors.New("not a picture this plugin may fetch")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref, nil)
	if err != nil {
		return nil, err
	}
	resp, err := x.c.Do(req)
	if err != nil {
		return nil, errors.New("could not reach " + u.Hostname())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", u.Hostname(), resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("picture too large")
	}
	return b, nil
}

// grab gets a picture whatever its source. size is TMDB's (original, w780...);
// the other sources have one size.
func (a *app) grab(ctx context.Context, size, ref string, limit int64) ([]byte, error) {
	if tmdbFile.MatchString(ref) {
		return a.tmdb.picture(ctx, size, ref, limit)
	}
	return a.more.download(ctx, ref, limit)
}

// langBonus is the part of a picture's score that comes from its language.
func langBonus(art, lang, want string, textless bool) float64 {
	switch {
	case art == "backdrop" && lang == "":
		return 100
	case art != "backdrop" && textless && lang == "":
		return 200
	case lang == want:
		return 100
	case lang == "en":
		return 40
	}
	return 0
}

func (x *extra) getJSON(ctx context.Context, name, addr string, head map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	resp, err := x.c.Do(req)
	if err != nil {
		return errors.New("could not reach " + name)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil // it has nothing for this title
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errors.New(name + " did not accept the API key")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%s answered %d", name, resp.StatusCode)
	}
	return json.Unmarshal(raw, out)
}

// fanart lists FanArt.tv's pictures. id is the TMDB id for a movie and the
// TheTVDB id for a show; season is -1 unless one season's posters are wanted.
func (x *extra) fanart(ctx context.Context, movie bool, id int64, art string, season int, want string, textless bool) ([]candidate, error) {
	if x.fanKey == "" || id <= 0 {
		return nil, nil
	}
	seg, key := "tv", "tvposter"
	switch {
	case movie && art == "backdrop":
		seg, key = "movies", "moviebackground"
	case movie:
		seg, key = "movies", "movieposter"
	case season >= 0:
		key = "seasonposter"
	case art == "backdrop":
		key = "showbackground"
	}
	var res map[string]json.RawMessage
	// The key goes in a header, so it can't end up in a log.
	err := x.getJSON(ctx, "FanArt.tv", "https://webservice.fanart.tv/v3/"+seg+"/"+strconv.FormatInt(id, 10), map[string]string{"api-key": x.fanKey}, &res)
	if err != nil || res[key] == nil {
		return nil, err
	}
	var rows []struct {
		URL    string `json:"url"`
		Lang   string `json:"lang"`
		Likes  string `json:"likes"`
		Season string `json:"season"`
	}
	if json.Unmarshal(res[key], &rows) != nil {
		return nil, nil
	}
	var out []candidate
	for _, r := range rows {
		if season >= 0 && r.Season != strconv.Itoa(season) {
			continue
		}
		ref := r.URL
		if strings.HasPrefix(ref, "http://") {
			ref = "https://" + strings.TrimPrefix(ref, "http://")
		}
		id := picID(ref)
		if id == "" {
			continue
		}
		lang := r.Lang
		if lang == "00" {
			lang = "" // FanArt's mark for a picture with no words
		}
		likes, _ := strconv.Atoi(r.Likes)
		out = append(out, candidate{File: id, URL: ref, Thumb: strings.Replace(ref, "/fanart/", "/preview/", 1),
			Lang: lang, Source: "FanArt", Score: 25 + float64(min(likes, 15))*3 + langBonus(art, lang, want, textless)})
	}
	return out, nil
}

// tvdbLang turns TheTVDB's three-letter language into the two-letter one.
var tvdbLang = map[string]string{"eng": "en", "fra": "fr", "deu": "de", "spa": "es", "ita": "it", "jpn": "ja", "por": "pt", "nld": "nl", "rus": "ru", "kor": "ko", "zho": "zh", "swe": "sv", "dan": "da", "nor": "no", "fin": "fi", "pol": "pl"}

func (x *extra) signIn(ctx context.Context) (string, error) {
	x.mu.Lock()
	tok, at := x.token, x.gotAt
	x.mu.Unlock()
	if tok != "" && time.Since(at) < 20*24*time.Hour {
		return tok, nil
	}
	body, _ := json.Marshal(map[string]string{"apikey": x.tvdbKey})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api4.thetvdb.com/v4/login", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := x.c.Do(req)
	if err != nil {
		return "", errors.New("could not reach TheTVDB")
	}
	defer resp.Body.Close()
	var res struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return "", errors.New("TheTVDB did not accept the API key")
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &res) != nil || res.Data.Token == "" {
		return "", fmt.Errorf("TheTVDB's sign-in answered %d", resp.StatusCode)
	}
	x.mu.Lock()
	x.token, x.gotAt = res.Data.Token, time.Now()
	x.mu.Unlock()
	return res.Data.Token, nil
}

type tvdbArt struct {
	Image     string  `json:"image"`
	Thumbnail string  `json:"thumbnail"`
	Language  *string `json:"language"`
	Type      int     `json:"type"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
}

func (x *extra) tvdbRows(rows []tvdbArt, art, want string, textless bool, only int) []candidate {
	var out []candidate
	for _, r := range rows {
		if only > 0 && r.Type != 0 && r.Type != only {
			continue
		}
		id := picID(r.Image)
		if id == "" {
			continue
		}
		lang := ""
		if r.Language != nil {
			lang = *r.Language
			if two := tvdbLang[lang]; two != "" {
				lang = two
			}
		}
		thumb := r.Thumbnail
		if picID(thumb) == "" {
			thumb = r.Image
		}
		out = append(out, candidate{File: id, URL: r.Image, Thumb: thumb, Lang: lang, Width: r.Width, Height: r.Height,
			Source: "TVDB", Score: 40 + langBonus(art, lang, want, textless)})
	}
	return out
}

// tvdb lists TheTVDB's pictures for a show, or for one season when season is 0 or more.
func (x *extra) tvdb(ctx context.Context, showID int64, art string, season int, want string, textless bool) ([]candidate, error) {
	if x.tvdbKey == "" || showID <= 0 {
		return nil, nil
	}
	tok, err := x.signIn(ctx)
	if err != nil {
		return nil, err
	}
	head := map[string]string{"Authorization": "Bearer " + tok}
	base := "https://api4.thetvdb.com/v4"
	id := strconv.FormatInt(showID, 10)
	if season < 0 {
		kind := "2"
		if art == "backdrop" {
			kind = "3"
		}
		var res struct {
			Data struct {
				Artworks []tvdbArt `json:"artworks"`
			} `json:"data"`
		}
		if err := x.getJSON(ctx, "TheTVDB", base+"/series/"+id+"/artworks?type="+kind, head, &res); err != nil {
			return nil, err
		}
		return x.tvdbRows(res.Data.Artworks, art, want, textless, 0), nil
	}
	var show struct {
		Data struct {
			Seasons []struct {
				ID     int64 `json:"id"`
				Number int   `json:"number"`
				Type   struct {
					Type string `json:"type"`
				} `json:"type"`
			} `json:"seasons"`
		} `json:"data"`
	}
	if err := x.getJSON(ctx, "TheTVDB", base+"/series/"+id+"/extended", head, &show); err != nil {
		return nil, err
	}
	for _, s := range show.Data.Seasons {
		if s.Number != season || s.Type.Type != "official" {
			continue
		}
		var res struct {
			Data struct {
				Artwork []tvdbArt `json:"artwork"`
			} `json:"data"`
		}
		if err := x.getJSON(ctx, "TheTVDB", base+"/seasons/"+strconv.FormatInt(s.ID, 10)+"/extended", head, &res); err != nil {
			return nil, err
		}
		return x.tvdbRows(res.Data.Artwork, art, want, textless, 7), nil // 7 is a season poster
	}
	return nil, nil
}

// tvdbID is a show's TheTVDB id, which TMDB knows.
func (a *app) tvdbID(ctx context.Context, tmdbID int64) int64 {
	x := a.more
	x.mu.Lock()
	id, ok := x.tvdbOf[tmdbID]
	x.mu.Unlock()
	if ok {
		return id
	}
	var res struct {
		TVDB int64 `json:"tvdb_id"`
	}
	if err := a.tmdb.get(ctx, "/tv/"+strconv.FormatInt(tmdbID, 10)+"/external_ids", nil, &res); err != nil {
		return 0
	}
	x.mu.Lock()
	x.tvdbOf[tmdbID] = res.TVDB
	x.mu.Unlock()
	return res.TVDB
}

// candidates lists the pictures a title (or, for art "s3", one of its seasons)
// could use, from every source the owner set up, best first. TMDB is the one
// that must answer; the others add to it when they can.
func (a *app) candidates(ctx context.Context, t title, art string) ([]candidate, error) {
	season, isSeason := seasonOf(art)
	if !isSeason {
		season = -1
	}
	textless := a.st.textless()
	if isSeason {
		textless = a.st.seasonTextless()
	}
	movie := t.Kind == "movie"
	kindArt := art
	if isSeason {
		kindArt = "poster"
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var extras []candidate
	add := func(name string, f func(context.Context) ([]candidate, error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A slow source must not hold the page up.
			c, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
			defer stop()
			cs, err := f(c)
			if err != nil {
				log.Printf("%s: %s: %v", t.Name, name, err)
			}
			mu.Lock()
			extras = append(extras, cs...)
			mu.Unlock()
		}()
	}
	want := a.tmdb.lang
	if a.more.fanKey != "" || a.more.tvdbKey != "" {
		if movie {
			add("FanArt.tv", func(c context.Context) ([]candidate, error) {
				return a.more.fanart(c, true, t.TMDB, kindArt, -1, want, textless)
			})
		} else {
			add("FanArt.tv and TheTVDB", func(c context.Context) ([]candidate, error) {
				id := a.tvdbID(c, t.TMDB)
				if id == 0 {
					return nil, nil
				}
				fa, err := a.more.fanart(c, false, id, kindArt, season, want, textless)
				tv, err2 := a.more.tvdb(c, id, kindArt, season, want, textless)
				if err == nil {
					err = err2
				}
				return append(fa, tv...), err
			})
		}
	}
	var cs []candidate
	var err error
	if isSeason {
		cs, err = a.tmdb.seasonImages(ctx, t.TMDB, season, textless)
	} else {
		cs, err = a.tmdb.images(ctx, t.Kind, t.TMDB, art, textless)
	}
	wg.Wait()
	if err != nil && len(extras) == 0 {
		return nil, err
	}
	cs = append(cs, extras...)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Score > cs[j].Score })
	if len(cs) > 100 {
		cs = cs[:100]
	}
	a.remember(cs)
	return cs, nil
}

// check tries each picture source once, for the test button.
func (a *app) checkSources(ctx context.Context) []map[string]any {
	row := func(name string, set bool, err error) map[string]any {
		m := map[string]any{"name": name, "set": set, "ok": set && err == nil}
		if set && err != nil {
			m["note"] = err.Error()
		}
		return m
	}
	var out []map[string]any
	var any map[string]json.RawMessage
	var err error
	if a.tmdb.key != "" {
		err = a.tmdb.get(ctx, "/configuration", nil, &any)
	}
	out = append(out, row("TMDB", a.tmdb.key != "", err))
	err = nil
	if a.more.fanKey != "" {
		err = a.more.getJSON(ctx, "FanArt.tv", "https://webservice.fanart.tv/v3/movies/603", map[string]string{"api-key": a.more.fanKey}, &any)
	}
	out = append(out, row("FanArt.tv", a.more.fanKey != "", err))
	err = nil
	if a.more.tvdbKey != "" {
		a.more.mu.Lock()
		a.more.token = "" // sign in afresh, so the key itself is what is tested
		a.more.mu.Unlock()
		_, err = a.more.signIn(ctx)
	}
	out = append(out, row("TheTVDB", a.more.tvdbKey != "", err))
	err = nil
	if omdbKey != "" {
		_, err = a.omdbAwards(ctx, "tt0111161")
	}
	out = append(out, row("OMDb", omdbKey != "", err))
	err = nil
	if mdbKey != "" {
		err = a.more.getJSON(ctx, "MDBList", "https://api.mdblist.com/user?"+url.Values{"apikey": {mdbKey}}.Encode(), nil, &any)
	}
	out = append(out, row("MDBList", mdbKey != "", err))
	err = nil
	if traktID != "" {
		var rows []json.RawMessage
		err = a.more.getJSON(ctx, "Trakt", "https://api.trakt.tv/movies/trending?limit=1",
			map[string]string{"User-Agent": "Postarr/1.0", "trakt-api-version": "2", "trakt-api-key": traktID}, &rows)
	}
	out = append(out, row("Trakt", traktID != "", err))
	return out
}

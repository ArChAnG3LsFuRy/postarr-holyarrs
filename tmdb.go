package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// tmdb finds artwork on The Movie Database.
type tmdb struct {
	key  string
	lang string
	c    *http.Client
}

func newTMDB(key, lang string) *tmdb {
	if lang == "" {
		lang = "en"
	}
	return &tmdb{key: key, lang: lang, c: &http.Client{Timeout: 30 * time.Second}}
}

// candidate is one picture a title could use.
type candidate struct {
	File   string  `json:"file"` // TMDB file name, like abc123.jpg
	Lang   string  `json:"lang"`
	Width  int     `json:"w"`
	Height int     `json:"h"`
	Score  float64 `json:"score"`
	Source string  `json:"source"`
	// URL and Thumb are set for a picture that is not TMDB's: where the
	// full picture and a small copy of it are. File is then its short name.
	URL   string `json:"-"`
	Thumb string `json:"-"`
}

var tmdbFile = regexp.MustCompile(`^[A-Za-z0-9]{6,64}\.(jpg|png)$`)

// errNotOnTMDB is TMDB saying it has no such title, or no such page of it.
var errNotOnTMDB = errors.New("TMDB does not know this title")

func (t *tmdb) get(ctx context.Context, path string, q url.Values, out any) error {
	if t.key == "" {
		return errors.New("add your TMDB API key in the plugin's settings")
	}
	if q == nil {
		q = url.Values{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.themoviedb.org/3"+path, nil)
	if err != nil {
		return err
	}
	// A long key is a v4 token and goes in the header; a short one is a v3 key.
	if len(t.key) > 60 {
		req.Header.Set("Authorization", "Bearer "+t.key)
	} else {
		q.Set("api_key", t.key)
	}
	req.URL.RawQuery = q.Encode()
	resp, err := t.c.Do(req)
	if err != nil {
		// The address holds the key, so the error is never passed on as it is.
		return errors.New("could not reach TMDB")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("TMDB did not accept the API key")
	case resp.StatusCode == http.StatusNotFound:
		return errNotOnTMDB
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("TMDB answered %d", resp.StatusCode)
	}
	return json.Unmarshal(raw, out)
}

// images lists the posters or backdrops of a title, best first.
// With textless set, posters with no words on them come before the rest.
func (t *tmdb) images(ctx context.Context, kind string, id int64, art string, textless bool) ([]candidate, error) {
	seg := "movie"
	switch kind {
	case "movie":
	case "collection":
		seg = "collection"
	default:
		seg = "tv"
	}
	var res struct {
		Posters, Backdrops []struct {
			FilePath    string  `json:"file_path"`
			Lang        *string `json:"iso_639_1"`
			Width       int     `json:"width"`
			Height      int     `json:"height"`
			VoteAverage float64 `json:"vote_average"`
			VoteCount   int     `json:"vote_count"`
		}
	}
	q := url.Values{"include_image_language": {t.lang + ",en,null"}}
	if err := t.get(ctx, "/"+seg+"/"+strconv.FormatInt(id, 10)+"/images", q, &res); err != nil {
		return nil, err
	}
	rows := res.Posters
	if art == "backdrop" {
		rows = res.Backdrops
	}
	out := make([]candidate, 0, len(rows))
	for _, r := range rows {
		f := r.FilePath
		if len(f) > 0 && f[0] == '/' {
			f = f[1:]
		}
		if !tmdbFile.MatchString(f) {
			continue
		}
		c := candidate{File: f, Width: r.Width, Height: r.Height, Source: "TMDB"}
		if r.Lang != nil {
			c.Lang = *r.Lang
		}
		// Same idea as Postarr's own ranking: the wanted language first, then
		// what people voted for, with a little for size.
		c.Score = r.VoteAverage*10 + float64(min(r.VoteCount, 20))
		switch {
		case art == "backdrop" && c.Lang == "":
			c.Score += 100 // a background with no text on it
		case art == "poster" && textless && c.Lang == "":
			c.Score += 200 // TMDB files a poster with no words under no language
		case c.Lang == t.lang:
			c.Score += 100
		case c.Lang == "en":
			c.Score += 40
		}
		if r.Width >= 1000 {
			c.Score += 5
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 60 {
		out = out[:60]
	}
	return out, nil
}

// picture downloads one TMDB picture at the given size (w342, w780, original...).
func (t *tmdb) picture(ctx context.Context, size, file string, limit int64) ([]byte, error) {
	if !tmdbFile.MatchString(file) {
		return nil, errors.New("not a TMDB picture")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://image.tmdb.org/t/p/"+size+"/"+file, nil)
	if err != nil {
		return nil, err
	}
	resp, err := t.c.Do(req)
	if err != nil {
		return nil, errors.New("could not reach TMDB's pictures")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TMDB's pictures answered %d", resp.StatusCode)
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

// seasonImages lists the posters of one season of a show, best first.
func (t *tmdb) seasonImages(ctx context.Context, showID int64, season int, textless bool) ([]candidate, error) {
	var res struct {
		Posters []struct {
			FilePath    string  `json:"file_path"`
			Lang        *string `json:"iso_639_1"`
			Width       int     `json:"width"`
			Height      int     `json:"height"`
			VoteAverage float64 `json:"vote_average"`
			VoteCount   int     `json:"vote_count"`
		}
	}
	q := url.Values{"include_image_language": {t.lang + ",en,null"}}
	err := t.get(ctx, "/tv/"+strconv.FormatInt(showID, 10)+"/season/"+strconv.Itoa(season)+"/images", q, &res)
	if err != nil {
		if errors.Is(err, errNotOnTMDB) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]candidate, 0, len(res.Posters))
	for _, r := range res.Posters {
		f := strings.TrimPrefix(r.FilePath, "/")
		if !tmdbFile.MatchString(f) {
			continue
		}
		c := candidate{File: f, Width: r.Width, Height: r.Height, Source: "TMDB"}
		if r.Lang != nil {
			c.Lang = *r.Lang
		}
		c.Score = r.VoteAverage*10 + float64(min(r.VoteCount, 20))
		switch {
		case textless && c.Lang == "":
			c.Score += 200
		case c.Lang == t.lang:
			c.Score += 100
		case c.Lang == "en":
			c.Score += 40
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 60 {
		out = out[:60]
	}
	return out, nil
}

// seasonPoster is the best poster for one season of a show, or "" when TMDB has none.
func (t *tmdb) seasonPoster(ctx context.Context, showID int64, season int, textless bool) (string, error) {
	cs, err := t.seasonImages(ctx, showID, season, textless)
	if err != nil || len(cs) == 0 {
		return "", err
	}
	return cs[0].File, nil
}

// collectionOf is the TMDB collection (a film series) a movie belongs to, or 0.
func (t *tmdb) collectionOf(ctx context.Context, movieID int64) (int64, error) {
	var res struct {
		In *struct {
			ID int64 `json:"id"`
		} `json:"belongs_to_collection"`
	}
	if err := t.get(ctx, "/movie/"+strconv.FormatInt(movieID, 10), nil, &res); err != nil {
		return 0, err
	}
	if res.In == nil {
		return 0, nil
	}
	return res.In.ID, nil
}

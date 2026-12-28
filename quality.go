package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// qualityOf works out what badges a title should carry from the files
// HolyArrs has for it. A movie takes its best file. A show takes what most
// of its episodes are, so one odd episode doesn't decide the badge.
func (h *hub) qualityOf(ctx context.Context, t title) quality {
	id, kind := t.ID, t.Kind
	var found []quality
	sid := strconv.FormatInt(id, 10)
	paths := []string{"/api/v1/titles/" + sid}
	if kind != "movie" {
		// files=1 asks for each episode's file; without it there is nothing to read.
		paths = append(paths, "/api/v1/titles/"+sid+"/episodes?files=1")
	}
	var scores quality
	for i, p := range paths {
		var raw any
		ask := func(ctx context.Context) error { return h.call(ctx, http.MethodGet, p, nil, &raw) }
		var err error
		if i == 0 {
			c, cancel := context.WithTimeout(ctx, readTime)
			err = ask(c)
			cancel()
		} else {
			err = h.askEpisodes(ctx, ask)
		}
		if noAnswer(err) {
			scores.unsure = "HolyArrs"
		}
		if err == nil {
			collect(raw, &found)
			if i == 0 {
				readScores(raw, &scores)
				readTitle(raw, &scores)
				// Which poster HolyArrs shows: read here, so no extra call is needed.
				scores.hubArt, scores.hubRead = artNames(raw), true
			}
		}
	}
	// HolyArrs' own title page gets its outside ratings from its details
	// extras route, which knows more than the title row does; ask that too.
	if t.TMDB > 0 && (kind == "movie" || kind == "show") {
		var extras struct {
			Scores []struct {
				Source string  `json:"source"`
				Value  float64 `json:"value"`
				Max    float64 `json:"max"`
			} `json:"scores"`
		}
		c, cancel := context.WithTimeout(ctx, readTime)
		err := h.call(c, http.MethodGet, "/api/v1/extras/"+kind+"/"+strconv.FormatInt(t.TMDB, 10), nil, &extras)
		cancel()
		if noAnswer(err) {
			scores.unsure = "HolyArrs"
		}
		if err == nil {
			for _, s := range extras.Scores {
				if s.Value <= 0 || s.Max <= 0 {
					continue
				}
				n := int(s.Value/s.Max*100 + 0.5)
				switch s.Source {
				case "imdb":
					scores.IMDb = s.Value / s.Max * 10
				case "rt_critics":
					scores.RT = &n
				case "metacritic":
					scores.Metacritic = &n
				case "letterboxd":
					scores.Letterboxd = s.Value / s.Max * 5
				case "rt_audience":
					scores.Audience = &n
				case "trakt":
					scores.Trakt = &n
				}
			}
		}
	}
	q := pick(found, kind == "movie")
	q.IMDb, q.RT, q.Metacritic, q.Letterboxd, q.TMDB = scores.IMDb, scores.RT, scores.Metacritic, scores.Letterboxd, scores.TMDB
	q.Audience, q.Trakt, q.Rating, q.Language = scores.Audience, scores.Trakt, scores.Rating, scores.Language
	q.hubArt, q.hubRead, q.unsure = scores.hubArt, scores.hubRead, scores.unsure
	// What the files say together.
	for _, f := range found {
		if f.Added.After(q.Added) {
			q.Added = f.Added
		}
	}
	if kind == "movie" {
		q.Versions = len(found)
		if q.Runtime = scores.Runtime; q.Runtime == 0 {
			q.Runtime = pick(found, true).Runtime
		}
	} else {
		q.Status, q.Episodes = scores.Status, len(found)
		q.Runtime, q.Edition = 0, ""
	}
	return q
}

// readScores takes the scores off a title as HolyArrs sent it.
func readScores(raw any, q *quality) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	if inner, ok := m["title"].(map[string]any); ok {
		m = inner
	}
	if f, ok := m["score"].(float64); ok && f > 0 && f <= 10 {
		q.TMDB = f
	}
	if f, ok := m["imdb_rating"].(float64); ok && f > 0 && f <= 10 {
		q.IMDb = f
	}
	if f, ok := m["rotten_tomatoes"].(float64); ok && f >= 0 && f <= 100 {
		n := int(f)
		q.RT = &n
	}
	if f, ok := m["metacritic"].(float64); ok && f >= 0 && f <= 100 {
		n := int(f)
		q.Metacritic = &n
	}
}

// readTitle takes what the title itself says: its rating, language, length
// and, for a show, whether it is still running.
func readTitle(raw any, q *quality) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	if inner, ok := m["title"].(map[string]any); ok {
		m = inner
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := field(m, k).(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	q.Rating = str("rating", "content_rating", "certification")
	q.Language = strings.ToLower(str("original_language"))
	q.Status = str("status")
	q.Runtime = int(num(field(m, "runtime_minutes")))
}

// collect walks whatever HolyArrs sent and gathers every file's quality. A
// file is any object with a "quality" object inside; its "media_info" is
// looked at too, for Atmos and for anything the quality leaves out.
func collect(v any, out *[]quality) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			collect(e, out)
		}
	case map[string]any:
		if qm, ok := field(x, "quality").(map[string]any); ok {
			var q quality
			b, _ := json.Marshal(lower(qm))
			_ = json.Unmarshal(b, &q)
			if s, ok := field(qm, "resolution").(string); ok && q.Resolution == 0 {
				q.Resolution, _ = strconv.Atoi(strings.TrimRight(strings.ToLower(s), "pi"))
			}
			mi, ok := field(x, "media_info").(map[string]any)
			if !ok {
				mi, _ = field(x, "mediainfo").(map[string]any)
			}
			if mi != nil {
				fromMediaInfo(mi, &q)
				if l, ok := field(mi, "audio_languages").([]any); ok {
					q.AudioLangs = len(l)
				}
				if l, ok := field(mi, "subtitle_languages").([]any); ok {
					q.SubLangs = len(l)
				}
				q.Runtime = int(num(field(mi, "runtime_seconds"))) / 60
			}
			// Where the file came from: the quality says, or the step does ("2160p_web").
			src, _ := field(qm, "source").(string)
			if src == "" && mi != nil {
				if step, ok := field(mi, "step").(string); ok {
					if _, after, found := strings.Cut(step, "_"); found {
						src = after
					}
				}
			}
			q.Source = sourceOf(src)
			for _, k := range []string{"release_name", "relative_path", "path"} {
				if s, ok := field(x, k).(string); ok && q.Edition == "" {
					q.Edition = editionOf(s)
				}
			}
			if s, ok := field(x, "added_at").(string); ok {
				q.Added, _ = time.Parse(time.RFC3339Nano, s)
			}
			if !q.empty() {
				*out = append(*out, q)
			}
		}
		for _, e := range x {
			collect(e, out)
		}
	}
}

// field reads a key whatever its capitals.
func field(m map[string]any, key string) any {
	for k, v := range m {
		if strings.EqualFold(strings.ReplaceAll(k, "_", ""), strings.ReplaceAll(key, "_", "")) {
			return v
		}
	}
	return nil
}

func lower(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

// fromMediaInfo fills in what the file itself says, where the quality is silent.
func fromMediaInfo(mi map[string]any, q *quality) {
	b, _ := json.Marshal(mi)
	all := strings.ToLower(string(b))
	if strings.Contains(all, "atmos") {
		q.Atmos = true
	}
	if q.Resolution == 0 {
		if hgt := num(field(mi, "height")); hgt > 0 {
			wid := num(field(mi, "width"))
			// A wide film is short: 3840x1600 is still 4K.
			switch {
			case wid >= 3000 || hgt >= 2000:
				q.Resolution = 2160
			case wid >= 1800 || hgt >= 1000:
				q.Resolution = 1080
			case wid >= 1200 || hgt >= 700:
				q.Resolution = 720
			default:
				q.Resolution = int(hgt)
			}
		}
	}
	if len(q.HDR) == 0 {
		if s, ok := field(mi, "hdr").(string); ok && s != "" {
			q.HDR = []string{s}
		}
	}
	if q.Audio == "" {
		for _, k := range []string{"audio_codec", "audio", "audio_format"} {
			if s, ok := field(mi, k).(string); ok && s != "" {
				q.Audio = s
				break
			}
		}
	}
}

func pick(found []quality, best bool) quality {
	if len(found) == 0 {
		return quality{}
	}
	if best {
		sort.SliceStable(found, func(i, j int) bool {
			if found[i].Resolution != found[j].Resolution {
				return found[i].Resolution > found[j].Resolution
			}
			return len(found[i].HDR) > len(found[j].HDR)
		})
		return found[0]
	}
	count := map[string]int{}
	first := map[string]quality{}
	for _, q := range found {
		k := resolutionBadge(q) + "|" + audioBadge(q)
		count[k]++
		if _, ok := first[k]; !ok {
			first[k] = q
		}
	}
	var top string
	for k, n := range count {
		if n > count[top] || (n == count[top] && k > top) {
			top = k
		}
	}
	return first[top]
}

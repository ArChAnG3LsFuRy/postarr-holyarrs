package main

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What TMDB and OMDb add to a title's badges: where it streams, who made
// and aired it, whether it is trending or popular, and its big awards.

var omdbKey = strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_OMDB_API_KEY"))

type facts struct {
	Streaming, Network, Studio, IMDb string
	Popular                          bool
	at                               time.Time
}

var (
	factMu    sync.Mutex
	factOf    = map[string]facts{}
	trendOf   = map[string]map[int64]bool{}
	trendAt   = map[string]time.Time{}
	omdbDay   string
	omdbCalls int
)

// omdbDaily keeps well under OMDb's free 1,000 questions a day.
const omdbDaily = 800

// tmdbFacts asks TMDB about one title, and remembers the answer for half a
// day. It is false when TMDB doesn't answer and never has.
func (a *app) tmdbFacts(ctx context.Context, t title) (facts, bool) {
	kind := "tv"
	if t.Kind == "movie" {
		kind = "movie"
	}
	key := kind + strconv.FormatInt(t.TMDB, 10)
	factMu.Lock()
	f, ok := factOf[key]
	factMu.Unlock()
	if ok && time.Since(f.at) < 12*time.Hour {
		return f, true
	}
	type named struct {
		Name string `json:"name"`
	}
	var res struct {
		IMDb       string  `json:"imdb_id"`
		Popularity float64 `json:"popularity"`
		Companies  []named `json:"production_companies"`
		Networks   []named `json:"networks"`
		External   struct {
			IMDb string `json:"imdb_id"`
		} `json:"external_ids"`
		Watch struct {
			Results map[string]struct {
				Flatrate []struct {
					Name string `json:"provider_name"`
				} `json:"flatrate"`
			} `json:"results"`
		} `json:"watch/providers"`
	}
	q := url.Values{"append_to_response": {"watch/providers,external_ids"}}
	if err := a.tmdb.get(ctx, "/"+kind+"/"+strconv.FormatInt(t.TMDB, 10), q, &res); err != nil {
		return f, ok // what was known before, if anything
	}
	f = facts{IMDb: res.IMDb, at: time.Now()}
	if f.IMDb == "" {
		f.IMDb = res.External.IMDb
	}
	// The same lines Postarr draws: over 50 for a movie, over 30 for a show.
	f.Popular = res.Popularity > 30 && (kind == "tv" || res.Popularity > 50)
	if len(res.Companies) > 0 {
		f.Studio = res.Companies[0].Name
	}
	if len(res.Networks) > 0 {
		f.Network = res.Networks[0].Name
	}
	if us := res.Watch.Results["US"]; len(us.Flatrate) > 0 {
		f.Streaming = us.Flatrate[0].Name
	}
	factMu.Lock()
	if len(factOf) > 5000 {
		factOf = map[string]facts{}
	}
	factOf[key] = f
	factMu.Unlock()
	return f, true
}

// trending says whether a title is on TMDB's trending list this week, and
// whether that is known.
func (a *app) trending(ctx context.Context, t title) (on, known bool) {
	kind := "tv"
	if t.Kind == "movie" {
		kind = "movie"
	}
	factMu.Lock()
	list, at := trendOf[kind], trendAt[kind]
	factMu.Unlock()
	if list == nil || time.Since(at) > 6*time.Hour {
		var res struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
		}
		if err := a.tmdb.get(ctx, "/trending/"+kind+"/week", nil, &res); err == nil {
			list = map[int64]bool{}
			for _, r := range res.Results {
				list[r.ID] = true
			}
			factMu.Lock()
			trendOf[kind], trendAt[kind] = list, time.Now()
			factMu.Unlock()
		}
	}
	return list[t.TMDB], list != nil
}

var (
	oscarWon = regexp.MustCompile(`(?i)won\s+\d+\s+oscar`)
	oscarNom = regexp.MustCompile(`(?i)nominated\s+for\s+\d+\s+oscar`)
	emmyWon  = regexp.MustCompile(`(?i)won\s+\d+\s+(primetime\s+)?emmy`)
)

// readAwards reads OMDb's one line of awards, as Postarr does.
func readAwards(s string) award {
	return award{Oscar: oscarWon.MatchString(s), Nominee: oscarNom.MatchString(s), Emmy: emmyWon.MatchString(s)}
}

func (a *app) omdbAwards(ctx context.Context, imdb string) (award, error) {
	var res struct {
		Awards string `json:"Awards"`
	}
	addr := "https://www.omdbapi.com/?" + url.Values{"apikey": {omdbKey}, "i": {imdb}}.Encode()
	if err := a.more.getJSON(ctx, "OMDb", addr, nil, &res); err != nil {
		return award{}, err
	}
	return readAwards(res.Awards), nil
}

var imdbID = regexp.MustCompile(`^tt\d{5,10}$`)

// awards is a title's awards, asked of OMDb once and kept for a month.
func (a *app) awards(ctx context.Context, imdb string) award {
	if omdbKey == "" || !imdbID.MatchString(imdb) {
		return award{}
	}
	got, ok := a.st.award(imdb)
	if ok && time.Since(time.Unix(got.At, 0)) < 30*24*time.Hour {
		return got
	}
	factMu.Lock()
	if day := time.Now().Format("2006-01-02"); day != omdbDay {
		omdbDay, omdbCalls = day, 0
	}
	omdbCalls++
	over := omdbCalls > omdbDaily
	factMu.Unlock()
	if over {
		return got
	}
	fresh, err := a.omdbAwards(ctx, imdb)
	if err != nil {
		return got
	}
	fresh.At = time.Now().Unix()
	a.st.setAward(imdb, fresh)
	return fresh
}

// enrich adds what TMDB and OMDb know, but only asks for the badges switched on.
func (a *app) enrich(ctx context.Context, t title, q *quality) {
	lay := a.st.layout()
	wantAwards := (lay.OscarWin.On || lay.OscarNom.On || lay.Emmy.On) && omdbKey != ""
	wantFacts := lay.Streaming.On || lay.Network.On || lay.Studio.On || lay.Popular.On
	wantTop := lay.Top250.On && mdbKey != "" && t.Kind == "movie"
	if t.TMDB <= 0 || a.tmdb.key == "" || !(wantAwards || wantFacts || wantTop || lay.Trending.On) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	imdb := t.IMDb
	if wantFacts || ((wantAwards || wantTop) && imdb == "") {
		f, known := a.tmdbFacts(ctx, t)
		if !known {
			q.unsure = "TMDB"
		}
		q.Streaming, q.Network, q.Studio, q.Popular = f.Streaming, f.Network, f.Studio, f.Popular
		if imdb == "" {
			imdb = f.IMDb
		}
	}
	if lay.Trending.On {
		var known bool
		if q.Trending, known = a.trending(ctx, t); !known {
			q.unsure = "TMDB"
		}
	}
	if wantAwards {
		w := a.awards(ctx, imdb)
		q.OscarWin, q.OscarNom, q.EmmyWin = w.Oscar, w.Nominee, w.Emmy
	}
	if wantTop && imdb != "" {
		q.Top250 = a.top250(ctx)[imdb] > 0
	}
}

// Logos are found by name: "Disney Plus", "Disney+" and "disney" are one brand.

var (
	logoMu  sync.Mutex
	logoIdx = map[string]map[string]string{}
	tier    = regexp.MustCompile(`(?i)\s+(premium|essential|basic|standard|with\s+ads|amazon\s+channel|apple\s+tv\s+channel)\s*$`)
	plusWrd = regexp.MustCompile(`(?i)\s*\bplus\b`)
)

func logoKey(s string) string {
	s = strings.ToLower(plusWrd.ReplaceAllString(s, "+"))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// brandKey is logoKey with the handful of names one service goes by made one.
func brandKey(s string) string {
	switch k := logoKey(tier.ReplaceAllString(strings.TrimSpace(s), "")); k {
	case "appletv+":
		return "appletv"
	case "amazon", "amazonprime", "amazonprimevideo":
		return "primevideo"
	case "hbomax":
		return "max"
	default:
		return k
	}
}

// findLogo is the picture for a streaming service, network or studio, or "".
func findLogo(folder, name string) string {
	name = strings.TrimSpace(tier.ReplaceAllString(strings.TrimSpace(name), ""))
	if name == "" {
		return ""
	}
	logoMu.Lock()
	idx := logoIdx[folder]
	if idx == nil {
		idx = map[string]string{}
		list, _ := fs.ReadDir(badgeFS, "badges/"+folder)
		for _, e := range list {
			idx[logoKey(strings.TrimSuffix(e.Name(), ".png"))] = "badges/" + folder + "/" + e.Name()
		}
		logoIdx[folder] = idx
	}
	logoMu.Unlock()
	k := logoKey(name)
	tries := []string{k, k + "+", strings.TrimSuffix(k, "+"), brandKey(name)}
	switch {
	case strings.Contains(k, "primevideo") || strings.HasPrefix(k, "amazon"):
		tries = append(tries, "primevideo", "amazon")
	case strings.HasPrefix(k, "disney") && folder == "streaming":
		tries = append(tries, "disney+", "disney")
	case strings.HasPrefix(k, "apple"):
		tries = append(tries, "appletv+", "appletv")
	case strings.HasPrefix(k, "hbo") || k == "max":
		tries = append(tries, "max", "hbo")
	case strings.HasPrefix(k, "paramount") && folder == "streaming":
		tries = append(tries, "paramount+")
	case strings.HasPrefix(k, "peacock"):
		tries = append(tries, "peacock")
	case strings.HasPrefix(k, "discovery") && folder == "streaming":
		tries = append(tries, "discovery+")
	}
	if first, _, more := strings.Cut(name, " "); more && folder == "streaming" {
		tries = append(tries, logoKey(first))
	}
	for _, t := range tries {
		if p := idx[t]; t != "" && p != "" {
			return p
		}
	}
	return ""
}

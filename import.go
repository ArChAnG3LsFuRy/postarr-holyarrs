package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Importing from the Postarr app. The app writes one file ("Export for
// HolyArrs") and the owner puts it in this plugin's data folder. Reading it
// changes nothing; importing only writes down what the app had already done,
// so the plugin carries on from there instead of starting again:
//
//   - the poster, backdrop and season posters chosen for each title, kept as
//     picked by hand, so automatic mode leaves them alone. Plex already has
//     them (the app put them there), so Plex's copies are not sent again;
//   - which badges are on, and where they sit;
//   - the automatic collection choices, and which collections in Plex the
//     app made, so they are brought up to date rather than made twice.
//
// The file holds no keys or passwords.

type exportTitle struct {
	Kind            string `json:"kind"`
	Title           string `json:"title"`
	TMDB            int64  `json:"tmdb"`
	IMDb            string `json:"imdb"`
	Poster          string `json:"poster"`
	PosterApplied   bool   `json:"posterApplied"`
	Backdrop        string `json:"backdrop"`
	BackdropApplied bool   `json:"backdropApplied"`
	Seasons         []struct {
		N       int    `json:"n"`
		Poster  string `json:"poster"`
		Applied bool   `json:"applied"`
	} `json:"seasons"`
}

type exportFile struct {
	Format          string                     `json:"format"`
	Version         int                        `json:"version"`
	AppVersion      string                     `json:"appVersion"`
	MadeUtc         string                     `json:"madeUtc"`
	Overlays        map[string]json.RawMessage `json:"overlays"`
	OverlayDefaults map[string]json.RawMessage `json:"overlayDefaults"`
	Titles          []exportTitle              `json:"titles"`
	CollectionArt   []struct {
		PlexKey string `json:"plexKey"`
		Poster  string `json:"poster"`
		TMDB    int64  `json:"tmdb"`
	} `json:"collectionArt"`
	AutoCollections struct {
		Sets []struct {
			Key      string `json:"key"`
			Enabled  bool   `json:"enabled"`
			MinItems *int   `json:"minItems"`
		} `json:"sets"`
		Custom []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
			Source  string `json:"source"`
			ListRef string `json:"listRef"`
		} `json:"custom"`
	} `json:"autoCollections"`
	Managed []struct {
		Section       string `json:"section"`
		SetKey        string `json:"setKey"`
		CollectionKey string `json:"collectionKey"`
		Title         string `json:"title"`
		ID            string `json:"id"`
	} `json:"managed"`
}

// findExport is the newest export file in the data folder, if there is one.
func (a *app) findExport() string {
	if a.data == "" {
		return ""
	}
	names, _ := filepath.Glob(filepath.Join(a.data, "postarr-export*.json"))
	best, when := "", int64(0)
	for _, n := range names {
		if st, err := os.Stat(n); err == nil && !st.IsDir() && st.ModTime().UnixNano() >= when {
			best, when = n, st.ModTime().UnixNano()
		}
	}
	return best
}

func readExport(file string) (*exportFile, error) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, errors.New("the export file could not be opened")
	}
	if st.Size() > 64<<20 {
		return nil, errors.New("the export file is too big to be one of Postarr's")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New("the export file could not be read")
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}) // a byte order mark, when an editor added one
	var x exportFile
	if json.Unmarshal(b, &x) != nil || x.Format != "postarr-export" {
		return nil, errors.New("that file is not a Postarr export")
	}
	if x.Version != 1 {
		return nil, errors.New("that export was made by a newer Postarr than this plugin understands: update the plugin")
	}
	return &x, nil
}

// exportRef turns the address the app kept for a picture into what this
// plugin knows a picture by: a TMDB file name, or the address itself for
// the other places it may fetch from. Anything else cannot be fetched again.
func exportRef(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return ""
	}
	if u.Hostname() == "image.tmdb.org" {
		if f := path.Base(u.Path); tmdbFile.MatchString(f) {
			return f
		}
		return ""
	}
	if pictureHosts[u.Hostname()] != "" && u.RawQuery == "" {
		return u.String()
	}
	return ""
}

// The app's name for each badge beside this plugin's.
func badgePairs(l *layout) map[string]*badgeCfg {
	return map[string]*badgeCfg{
		"resolution": &l.Resolution, "dynamicRange": &l.HDR, "audioCodec": &l.Audio, "contentRating": &l.ContentRating,
		"edition": &l.Edition, "language": &l.Language, "imdbRating": &l.IMDb, "rottenTomatoes": &l.RT,
		"audienceScore": &l.Audience, "oscarWinner": &l.OscarWin, "oscarNominee": &l.OscarNom, "emmyWinner": &l.Emmy,
		"streamingService": &l.Streaming, "network": &l.Network, "studio": &l.Studio, "showStatus": &l.Status,
		"episodeCount": &l.Episodes, "trending": &l.Trending, "popular": &l.Popular, "metacritic": &l.Metacritic,
		"newBadge": &l.New, "videoSource": &l.Source, "runtime": &l.Runtime, "versions": &l.Versions,
		"audioLanguages": &l.AudioLangs, "subtitleLanguages": &l.SubLangs, "letterboxd": &l.Letterboxd, "trakt": &l.Trakt,
		"imdbTop250": &l.Top250,
	}
}

type xy struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// importLayout is the plugin's badges set the way the app had them. Both
// measure a badge's place the same way (left edge on the left, right edge
// on the right, the middle in between), so places are taken as they are.
func importLayout(x *exportFile, cur layout) (layout, int) {
	out := defaultLayout()
	out.TMDB = cur.TMDB // the app has no badge for this one
	on := 0
	for name, b := range badgePairs(&out) {
		var enabled bool
		if json.Unmarshal(x.Overlays[name+"Enabled"], &enabled) != nil {
			continue
		}
		b.On = enabled
		if enabled {
			on++
		}
		var pos xy
		if raw, ok := x.Overlays[name+"Pos"]; ok && json.Unmarshal(raw, &pos) == nil {
			b.X, b.Y = pos.X, pos.Y
		}
	}
	var op float64
	if json.Unmarshal(x.Overlays["pillOpacity"], &op) == nil && op >= 0 && op <= 1 {
		if n := int(math.Round(op * 100)); n != defaultOpacity {
			out.Opacity = &n
		}
	}
	var size, defSize float64
	if json.Unmarshal(x.Overlays["badgeSizePct"], &size) == nil && json.Unmarshal(x.OverlayDefaults["badgeSizePct"], &defSize) == nil && size > 0 && defSize > 0 {
		if n := min(max(int(math.Round(size/defSize*100)), 50), 200); n != 100 {
			out.Size = &n
		}
	}
	return out.clean(), on
}

// importPlan says what an import would do, or did.
type importPlan struct {
	File       string   `json:"file"`
	Made       string   `json:"made"`
	App        string   `json:"app"`
	InFile     int      `json:"in_file"`    // titles in the file
	Posters    int      `json:"posters"`    // posters that would be kept
	Backdrops  int      `json:"backdrops"`  // backdrops
	Seasons    int      `json:"seasons"`    // season posters
	Already    int      `json:"already"`    // titles with a poster already picked here, left as they are
	NotApplied int      `json:"notapplied"` // suggested in the app but never sent to Plex
	NoMatch    []string `json:"nomatch"`    // not in HolyArrs' library
	NoMatchN   int      `json:"nomatch_n"`
	NoFetch    []string `json:"nofetch"` // pictures this plugin cannot fetch again
	NoFetchN   int      `json:"nofetch_n"`
	CollArt    int      `json:"collart"`
	BadgesOn   int      `json:"badges_on"`
	Sets       int      `json:"sets"`    // collection sets switched on
	Lists      int      `json:"lists"`   // followed lists
	NoList     []string `json:"nolist"`  // followed lists that can't be brought over, and why
	Managed    int      `json:"managed"` // collections in Plex taken over from the app
	Foreign    int      `json:"foreign"` // collections the app made that stay the app's
}

type importWhat struct{ Art, Badges, Colls bool }

func note(list *[]string, n *int, name string) {
	*n++
	if len(*list) < 15 {
		*list = append(*list, name)
	}
}

// importRun works out what the newest export would bring over and, with
// apply set, writes it down. Nothing is sent to HolyArrs or Plex here.
func (a *app) importRun(ctx context.Context, what importWhat, apply bool) (importPlan, error) {
	file := a.findExport()
	if file == "" {
		return importPlan{}, os.ErrNotExist
	}
	x, err := readExport(file)
	if err != nil {
		return importPlan{}, err
	}
	p := importPlan{File: filepath.Base(file), Made: x.MadeUtc, App: x.AppVersion, InFile: len(x.Titles)}
	ts, err := a.hub.titles(ctx)
	if err != nil {
		return p, errors.New("HolyArrs' library could not be read: " + err.Error())
	}
	byTMDB, byIMDb := map[string]int64{}, map[string]int64{}
	for _, t := range ts {
		if t.TMDB > 0 {
			byTMDB[t.Kind+":"+strconv.FormatInt(t.TMDB, 10)] = t.ID
		}
		if t.IMDb != "" {
			byIMDb[t.Kind+":"+t.IMDb] = t.ID
		}
	}

	// The artwork. Worked out on a copy; kept only when applying.
	choices := map[string]choice{}
	colls := map[string]collPick{}
	if what.Art {
		for _, t := range x.Titles {
			id := byTMDB[t.Kind+":"+strconv.FormatInt(t.TMDB, 10)]
			if id == 0 && t.IMDb != "" {
				id = byIMDb[t.Kind+":"+t.IMDb]
			}
			if id == 0 {
				note(&p.NoMatch, &p.NoMatchN, t.Title)
				continue
			}
			key := strconv.FormatInt(id, 10)
			c := a.st.chosen(id)
			changed := false
			switch {
			case t.Poster == "":
			case !t.PosterApplied:
				p.NotApplied++
			case c.Poster != "" && !c.Auto:
				p.Already++
			default:
				if ref := exportRef(t.Poster); ref == "" {
					note(&p.NoFetch, &p.NoFetchN, t.Title)
				} else {
					// Plex has this poster already when nothing here had replaced it.
					adopt := c.Poster == ""
					c.Poster, c.Auto, c.Sig, c.PlexSig, c.Pref, c.Adopt = ref, false, "", "", "", adopt
					p.Posters++
					changed = true
				}
			}
			if t.Backdrop != "" && t.BackdropApplied && c.Backdrop == "" {
				if ref := exportRef(t.Backdrop); ref != "" {
					c.Backdrop = ref
					p.Backdrops++
					changed = true
				}
			}
			copied := false
			for _, s := range t.Seasons {
				n := strconv.Itoa(s.N)
				if !s.Applied || s.N < 0 || c.Seasons[n].Hand {
					continue
				}
				ref := exportRef(s.Poster)
				if ref == "" {
					continue
				}
				if !copied { // copy before writing: the map is shared with the store
					copied = true
					m := map[string]seasonPick{}
					for k, v := range c.Seasons {
						m[k] = v
					}
					c.Seasons = m
				}
				c.Seasons[n] = seasonPick{File: ref, Hand: true, Adopt: c.Seasons[n].File == ""}
				p.Seasons++
				changed = true
			}
			if changed {
				choices[key] = c
			}
		}
		for _, c := range x.CollectionArt {
			if c.PlexKey == "" || a.st.coll(c.PlexKey).Poster != "" {
				continue
			}
			if ref := exportRef(c.Poster); ref != "" {
				colls[c.PlexKey] = collPick{Poster: ref, TMDB: c.TMDB}
				p.CollArt++
			}
		}
	}

	var lay layout
	if what.Badges {
		lay, p.BadgesOn = importLayout(x, a.st.layout())
	}

	// The automatic collections.
	cfg := a.st.autoColl()
	sets := map[string]setCfg{}
	var lists []listCfg
	mine := map[string]managed{}
	if what.Colls {
		known := map[string]bool{}
		for _, d := range setDefs {
			known[d.Key] = true
		}
		for _, s := range x.AutoCollections.Sets {
			if !known[s.Key] {
				continue
			}
			c := setCfg{On: s.Enabled}
			if s.MinItems != nil {
				c.Min = min(max(*s.MinItems, 1), 500)
			}
			sets[s.Key] = c
			if s.Enabled {
				p.Sets++
			}
		}
		custom := map[string]string{} // the app's id for a list -> this plugin's set key for it
		names := map[string]string{}  // a list followed here -> its name
		for _, l := range cfg.Lists {
			names[l.Ref] = l.Name
		}
		for _, c := range x.AutoCollections.Custom {
			if !c.Enabled || (c.Source != "mdblist" && c.Source != "trakt") {
				continue
			}
			name := strings.TrimSpace(c.Name)
			ref, ok := parseList(c.ListRef)
			if ok && !strings.HasPrefix(ref, c.Source+":") {
				ref, c.ListRef = "", "" // a number, but one of the other service's
			}
			if ref != "" && strings.EqualFold(names[ref], name) {
				custom[c.ID] = listKey(ref) // followed here already
				continue
			}
			added, refused := takeLists(slices.Concat(cfg.Lists, lists), []listCfg{{Name: name, Ref: c.ListRef}})
			if len(refused) > 0 {
				// Its collection stays the app's: taken over, it would be
				// deleted as one no list asks for.
				p.NoList = append(p.NoList, "“"+name+"” ("+refused[0].Why+")")
				continue
			}
			lists = append(lists, added...)
			names[ref] = name
			custom[c.ID] = listKey(ref)
		}
		p.Lists = len(lists)
		for _, m := range x.Managed {
			set := m.SetKey
			if set == "custom" {
				set = custom[m.CollectionKey]
			} else if !known[set] {
				set = ""
			}
			if m.ID == "" || m.Title == "" {
				continue
			}
			if _, have := cfg.Managed[m.ID]; have {
				continue
			}
			if set == "" {
				p.Foreign++ // a kind of collection this plugin does not make: it stays untouched
				continue
			}
			mine[m.ID] = managed{Set: set, Name: m.Title, Section: m.Section}
		}
		p.Managed = len(mine)
	}
	sort.Strings(p.NoMatch)
	sort.Strings(p.NoFetch)
	if !apply {
		return p, nil
	}

	a.st.change(func(s *saved) {
		for k, c := range choices {
			s.Choices[k] = c
		}
		if len(colls) > 0 && s.Collections == nil {
			s.Collections = map[string]collPick{}
		}
		for k, c := range colls {
			s.Collections[k] = c
		}
		if what.Badges {
			s.Layout = lay
		}
		if what.Colls {
			if s.AutoColl.Sets == nil {
				s.AutoColl.Sets = map[string]setCfg{}
			}
			for k, c := range sets {
				s.AutoColl.Sets[k] = c
			}
			added, _ := takeLists(s.AutoColl.Lists, lists)
			s.AutoColl.Lists = append(s.AutoColl.Lists, added...)
			if len(sets)+len(added)+len(mine) > 0 {
				s.AutoColl.Pending = true
				acForget()
			}
			if s.AutoColl.Managed == nil {
				s.AutoColl.Managed = map[string]managed{}
			}
			for k, m := range mine {
				s.AutoColl.Managed[k] = m
			}
			// Keeping them up to date changes Plex on its own; that stays the owner's to switch on.
		}
	})
	return p, nil
}

// importView is the Import from Postarr page.
func (a *app) importView(ctx context.Context, what importWhat, apply bool) map[string]any {
	out := map[string]any{"view": "import", "folder": a.data, "done": apply}
	p, err := a.importRun(ctx, what, apply)
	switch {
	case errors.Is(err, os.ErrNotExist):
		out["missing"] = true
		out["done"] = false
	case err != nil:
		out["error"] = err.Error()
		out["done"] = false
		out["plan"] = p
	default:
		out["plan"] = p
	}
	hand, _ := a.st.counts()
	out["hand"] = hand
	out["plex_on"] = a.plex.on()
	return out
}

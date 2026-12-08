package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Automatic mode keeps every title's poster right without being asked: it
// picks the best poster for titles nobody picked one for, draws the badges
// on, and draws them again when the file, the scores, the badge layout or
// the "no title" choice change. A poster picked by hand is never swapped for
// another; only its badges are kept up to date.

// drawVersion changes when the drawing itself changes, so every poster is
// drawn again after an update that alters how badges look.
const drawVersion = "2"

// signature says everything a finished poster depends on. The same
// signature means the poster HolyArrs has is still right.
func signature(file string, q quality, lay layout) string {
	var parts []string
	for _, p := range plan(q, lay) {
		parts = append(parts, fmt.Sprintf("%s=%s@%.3f,%.3f", p.name, p.text+p.tag, p.x, p.y))
	}
	// Only a changed opacity is added, so posters drawn before it existed stay right.
	if op := lay.opacity(); op != defaultOpacity {
		parts = append(parts, "opacity="+strconv.Itoa(op))
	}
	if sz := lay.size(); sz != 100 {
		parts = append(parts, "size="+strconv.Itoa(sz))
	}
	sum := sha256.Sum256([]byte(drawVersion + "|" + file + "|" + resolutionBadge(q) + "|" + audioBadge(q) + "|" + fmt.Sprint(parts)))
	return hex.EncodeToString(sum[:8])
}

var errNoPoster = errors.New("TMDB has no poster for this title")

// draw puts one picture on a title. For a poster it works out the badges
// first and, unless force is set, does nothing when the poster HolyArrs
// already has is the same. It reports whether anything was sent.
func (a *app) draw(ctx context.Context, t title, art, file string, auto, force bool) (bool, error) {
	lay := a.st.layout()
	var q quality
	var sig string
	if art == "poster" {
		if lay.any() {
			q = a.quality(ctx, t)
		}
		sig = signature(file, q, lay)
	}
	// Where the title is in Plex, when Plex is set up and has it.
	var plexKey string
	if a.plex.on() {
		plexKey, _ = a.plex.find(ctx, t)
	}
	c := a.st.chosen(t.ID)
	// A poster brought over from the Postarr app is in Plex already: only
	// HolyArrs needs it, and Plex's copy stays until something changes.
	adopt := art == "poster" && !force && c.Adopt && c.Poster == file
	toHub := force || art != "poster" || c.Poster != file || c.Sig != sig
	toPlex := plexKey != "" && !adopt && (force || art != "poster" || c.Poster != file || c.PlexSig != sig)
	if !toHub && !toPlex {
		return false, nil
	}
	// HolyArrs takes pictures up to 4000 pixels a side and 8 MB. TMDB's
	// "original" is made to fit; a large fixed size is the fallback.
	small := "w780"
	if art == "backdrop" {
		small = "w1280"
	}
	var last error
	for _, size := range []string{"original", small} {
		pic, err := a.grab(ctx, size, file, 20<<20)
		if err == nil {
			pic, err = addBadges(pic, q, lay)
		}
		if err == nil && toHub {
			// HolyArrs gets a copy small enough for it; Plex gets the full one.
			var forHub []byte
			if forHub, err = fitBytes(pic, hubBytes); err == nil {
				err = a.hub.setArtwork(ctx, t.ID, art, forHub)
			}
		}
		if err != nil {
			last = err
			continue
		}
		// Plex comes second and never undoes the first: a poster that could
		// not be sent to Plex is tried again at the next check.
		plexSig, where := c.PlexSig, "HolyArrs"
		if adopt {
			plexSig = sig
		}
		if !toHub {
			where = ""
		}
		if toPlex {
			if err := a.plex.upload(ctx, plexKey, art, pic); err != nil {
				log.Printf("%s: the %s could not be sent to Plex: %v", t.Name, art, err)
				plexSig = ""
			} else {
				plexSig = sig
				where = strings.TrimPrefix(where+" and Plex", " and ")
			}
		}
		a.st.choose(t.ID, art, file, auto, sig, plexSig)
		how := "picked by hand"
		if auto {
			how = "picked automatically"
		}
		if where != "" {
			log.Printf("%s: new %s saved to %s (%d KB, %d badges, %s)", t.Name, art, where, len(pic)/1024, len(plan(q, lay)), how)
		}
		return true, nil
	}
	return false, last
}

// quality is qualityOf, remembered for a couple of minutes: a show's poster
// and each of its season posters ask for the same thing one after another.
func (a *app) quality(ctx context.Context, t title) quality {
	a.mu.Lock()
	if e, ok := a.qcache[t.ID]; ok && time.Since(e.at) < 2*time.Minute {
		a.mu.Unlock()
		return e.q
	}
	a.mu.Unlock()
	q := a.hub.qualityOf(ctx, t)
	// A title HolyArrs has no file for may still have one in Plex; Plex then
	// says what it is like, so the poster there carries the right badges.
	if q.Resolution == 0 && q.Audio == "" && a.plex.on() {
		if key, _ := a.plex.find(ctx, t); key != "" {
			if f, err := a.plex.fileQuality(ctx, key, t.Kind == "movie"); err == nil {
				q.Resolution, q.HDR, q.Audio, q.Atmos = f.Resolution, f.HDR, f.Audio, f.Atmos
			} else {
				log.Printf("%s: could not read its file quality from Plex: %v", t.Name, err)
			}
		}
	}
	a.enrich(ctx, t, &q)
	a.mu.Lock()
	if len(a.qcache) > 500 {
		a.qcache = map[int64]qEntry{}
	}
	a.qcache[t.ID] = qEntry{q, time.Now()}
	a.mu.Unlock()
	return q
}

type qEntry struct {
	q  quality
	at time.Time
}

// seasonPref is what an automatic season pick depends on.
func (a *app) seasonPref() string {
	if a.st.seasonTextless() {
		return a.tmdb.lang + "/textless"
	}
	return a.tmdb.lang
}

// seasonOf reads the season number out of "s3"; ok is false for anything else.
func seasonOf(art string) (int, bool) {
	if len(art) < 2 || len(art) > 3 || art[0] != 's' {
		return 0, false
	}
	n, err := strconv.Atoi(art[1:])
	return n, err == nil && n >= 0
}

// plexSeasons lists a show's seasons in Plex: season number -> item.
func (a *app) plexSeasons(ctx context.Context, t title) (map[int]string, error) {
	if !a.plex.on() || t.Kind == "movie" {
		return nil, nil
	}
	showKey, err := a.plex.find(ctx, t)
	if err != nil || showKey == "" {
		return nil, err
	}
	return a.plex.seasons(ctx, showKey)
}

// sendSeason draws one season's poster with the show's badges and gives it
// to Plex. It does nothing when Plex already has exactly this, unless forced.
func (a *app) sendSeason(ctx context.Context, t title, n int, key string, p seasonPick, force bool) (bool, error) {
	lay := a.st.layout()
	var q quality
	if lay.any() {
		q = a.quality(ctx, t)
	}
	sig := signature(p.File, q, lay)
	if p.Adopt && !force {
		// Brought over from the Postarr app: Plex has this season poster already.
		p.Sig, p.Adopt = sig, false
		a.st.setSeason(t.ID, n, p)
		return false, nil
	}
	if p.Sig == sig && !force {
		return false, nil
	}
	p.Adopt = false
	pic, err := a.grab(ctx, "original", p.File, 20<<20)
	if err == nil {
		pic, err = addBadges(pic, q, lay)
	}
	if err == nil {
		err = a.plex.upload(ctx, key, "poster", pic)
	}
	if err != nil {
		return false, fmt.Errorf("season %d: %w", n, err)
	}
	p.Sig = sig
	a.st.setSeason(t.ID, n, p)
	return true, nil
}

// drawSeason saves one season poster the owner (or, with auto, Postarr) chose.
func (a *app) drawSeason(ctx context.Context, t title, n int, file string, auto bool) error {
	seasons, err := a.plexSeasons(ctx, t)
	if err != nil {
		return err
	}
	key := seasons[n]
	if key == "" {
		return errors.New("Plex has no such season of this show")
	}
	_, err = a.sendSeason(ctx, t, n, key, seasonPick{File: file, Hand: !auto, Pref: a.seasonPref()}, true)
	if err == nil {
		log.Printf("%s: season %d poster sent to Plex", t.Name, n)
	}
	return err
}

// syncSeasons gives each of a show's seasons in Plex its own poster, with
// the show's badges. HolyArrs has no season posters, so these go to Plex only.
// Season posters picked by hand are kept, and only redrawn when badges change.
// With pick unset (automatic mode off) no season gets a new poster chosen;
// the ones already sent are only kept in step with the badges.
func (a *app) syncSeasons(ctx context.Context, t title, pick bool) (int, error) {
	if t.TMDB == 0 || (!pick && len(a.st.chosen(t.ID).Seasons) == 0) {
		return 0, nil
	}
	seasons, err := a.plexSeasons(ctx, t)
	if err != nil || len(seasons) == 0 {
		return 0, err
	}
	pref, done := a.seasonPref(), 0
	c := a.st.chosen(t.ID)
	for n, key := range seasons {
		p := c.Seasons[strconv.Itoa(n)]
		if pick && !p.Hand && (p.File == "" || p.Pref != pref) {
			f, err := a.tmdb.seasonPoster(ctx, t.TMDB, n, a.st.seasonTextless())
			if err != nil {
				return done, err
			}
			if f == "" {
				f = "-"
			}
			if f != p.File {
				p.Sig = ""
			}
			p.File, p.Pref = f, pref
			a.st.setSeason(t.ID, n, p)
		}
		if p.File == "-" || p.File == "" {
			continue
		}
		sent, err := a.sendSeason(ctx, t, n, key, p, false)
		if err != nil {
			return done, err
		}
		if sent {
			done++
		}
	}
	if done > 0 {
		log.Printf("%s: %d season posters sent to Plex", t.Name, done)
	}
	return done, nil
}

// bestPoster is the poster automatic mode would pick for a title.
func (a *app) bestPoster(ctx context.Context, t title) (string, error) {
	if t.TMDB == 0 {
		return "", errNoPoster
	}
	cs, err := a.tmdb.images(ctx, t.Kind, t.TMDB, "poster", a.st.textless())
	if err != nil {
		return "", err
	}
	if len(cs) == 0 {
		return "", errNoPoster
	}
	return cs[0].File, nil
}

// prefKey is what an automatic pick depends on; when it changes, the pick is made again.
func (a *app) prefKey() string {
	if a.st.textless() {
		return a.tmdb.lang + "/textless"
	}
	return a.tmdb.lang
}

// syncOne brings one title's poster up to date. In automatic mode a title
// with no hand-picked poster gets the best one; otherwise only titles that
// already have a pick are looked at.
func (a *app) syncOne(ctx context.Context, t title, auto bool) (bool, error) {
	c := a.st.chosen(t.ID)
	file, picked := c.Poster, c.Auto
	switch {
	case c.Poster != "" && !c.Auto: // picked by hand: keep the picture
	case !auto:
		if c.Poster == "" {
			// No poster of its own, but its season posters may need redrawing.
			n, err := a.syncSeasons(ctx, t, false)
			return n > 0, err
		}
	case c.Poster == "" || c.Pref != a.prefKey():
		best, err := a.bestPoster(ctx, t)
		if err != nil {
			return false, err
		}
		file, picked = best, true
		a.st.setPref(t.ID, a.prefKey())
	}
	changed, err := a.draw(ctx, t, "poster", file, picked, false)
	if err == nil {
		n, serr := a.syncSeasons(ctx, t, auto)
		changed, err = changed || n > 0, serr
	}
	return changed, err
}

// runState is how the current or last run went, for the page.
type runState struct {
	Running bool      `json:"running"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
	Changed int       `json:"changed"`
	Failed  int       `json:"failed"`
	Last    string    `json:"last,omitempty"` // the last problem, in words
	Ended   time.Time `json:"ended"`
}

func (a *app) run() runState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// startSync looks at the whole library in the background (only, when given,
// the titles in only). It does nothing when a run is already going, except
// to remember that another is wanted after it.
func (a *app) startSync(only map[int64]bool) bool {
	a.mu.Lock()
	if a.state.Running {
		if only == nil {
			a.again = true
		} else {
			for id := range only {
				a.pending[id] = true
			}
		}
		a.mu.Unlock()
		return false
	}
	a.state = runState{Running: true}
	a.mu.Unlock()
	go func() {
		a.sync(a.ctx, only)
		a.mu.Lock()
		a.state.Running, a.state.Ended = false, time.Now()
		again := a.again
		a.again = false
		a.mu.Unlock()
		if again && a.ctx.Err() == nil {
			a.startSync(nil)
		}
	}()
	return true
}

func (a *app) sync(ctx context.Context, only map[int64]bool) {
	auto := a.st.auto()
	if only == nil {
		defer a.acKeep()
	}
	if only == nil && a.plex.on() {
		// A full look starts from what Plex has now, so new arrivals are found.
		_ = a.plex.load(ctx, true)
	}
	ts, err := a.hub.titles(ctx)
	if err != nil {
		a.mu.Lock()
		a.state.Last = "Could not read the library: " + err.Error()
		a.mu.Unlock()
		return
	}
	var todo []title
	for _, t := range ts {
		if (t.Kind != "movie" && t.Kind != "show") || (only != nil && !only[t.ID]) {
			continue
		}
		if c := a.st.chosen(t.ID); !auto && c.Poster == "" && len(c.Seasons) == 0 {
			continue
		}
		todo = append(todo, t)
	}
	sort.Slice(todo, func(i, j int) bool { return todo[i].Name < todo[j].Name })
	a.mu.Lock()
	a.state.Total = len(todo)
	a.mu.Unlock()
	for _, t := range todo {
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		changed, err := a.syncOne(c, t, auto)
		cancel()
		a.mu.Lock()
		a.state.Done++
		if changed {
			a.state.Changed++
		}
		if err != nil && !errors.Is(err, errNoPoster) {
			a.state.Failed++
			a.state.Last = t.Name + ": " + err.Error()
		}
		a.mu.Unlock()
		if err != nil && !errors.Is(err, errNoPoster) {
			log.Printf("%s: %v", t.Name, err)
		}
		// HolyArrs allows a plugin about 600 calls a minute; a title takes
		// three or four, so this keeps a long run well inside that.
		pause := 500 * time.Millisecond
		if err != nil {
			pause = 3 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
	s := a.run()
	log.Printf("library check done: %d titles, %d posters changed, %d problems", s.Total, s.Changed, s.Failed)
}

// schedule runs the regular checks and the ones that events ask for.
func (a *app) schedule(ctx context.Context) {
	first := time.After(30 * time.Second)
	// How often the whole library is looked at; the owner sets it in minutes.
	every := a.every
	if every <= 0 {
		every = 30 * time.Minute
	}
	daily := time.NewTicker(every)
	quick := time.NewTicker(45 * time.Second)
	defer daily.Stop()
	defer quick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first:
			if a.st.auto() {
				a.startSync(nil)
			}
		case <-daily.C:
			if a.st.auto() {
				a.startSync(nil)
			}
		case <-quick.C:
			// Titles that events named: a new title, a new or better file.
			a.mu.Lock()
			ids := a.pending
			if len(ids) > 0 && !a.state.Running {
				a.pending = map[int64]bool{}
			} else {
				ids = nil
			}
			a.mu.Unlock()
			if len(ids) > 0 {
				a.startSync(ids)
			}
		}
	}
}

// listen hears what happens in HolyArrs and notes the titles to look at.
func (a *app) listen(ctx context.Context) {
	for ctx.Err() == nil {
		j, err := a.hub.nextJob(ctx, "events")
		if errors.Is(err, errNoWork) {
			continue
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
			continue
		}
		var ev struct {
			Topic   string `json:"topic"`
			Kind    string `json:"kind"`
			ID      int64  `json:"id"`
			TitleID int64  `json:"title_id"`
		}
		if json.Unmarshal(j.Payload, &ev) != nil {
			continue
		}
		id := ev.TitleID
		if id == 0 && ev.Topic == "title" {
			id = ev.ID
		}
		// A title added, or a file added, replaced or removed. The plugin's
		// own poster save also arrives here as a title change; the signature
		// check makes that a no-op, so it can't go round in circles.
		if id > 0 && (ev.Topic == "title" || ev.Topic == "slot" || ev.Kind == "title_added" || ev.Kind == "file_replaced") {
			a.mu.Lock()
			a.pending[id] = true
			a.mu.Unlock()
		}
	}
}

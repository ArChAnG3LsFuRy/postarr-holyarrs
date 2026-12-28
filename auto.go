package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Automatic mode keeps every title's poster right without being asked: it
// picks the best poster for titles nobody picked one for, draws the badges
// on, and draws them again when the file, the scores, the badge layout or
// the "no title" choice change. A poster picked by hand is never swapped for
// another; only its badges are kept up to date.

// drawVersion changes when the drawing itself changes, so every poster is
// drawn again after an update that alters how badges look.
const drawVersion = "3" // 3: posters are trimmed to 2:3 before badges go on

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

// unsureError is a title left as it is because who didn't answer: without
// that its badges can't be known, and a poster drawn anyway could lose them.
type unsureError struct{ who string }

func (e *unsureError) Error() string {
	return "left as it is for now: " + e.who + " didn't answer, so its badges can't be known; the next check looks again"
}

// draw puts one picture on a title. For a poster it works out the badges
// first and, unless force is set, does nothing when the poster HolyArrs
// already has is the same. It reports whether anything was sent.
func (a *app) draw(ctx context.Context, t title, art, file string, auto, force bool) (bool, error) {
	lay := a.st.layout()
	var q quality
	var sig string
	var hubArt []string // the picture names HolyArrs' details for the title mention
	hubRead := false
	if art == "poster" {
		if lay.any() {
			q = a.quality(ctx, t)
			hubArt, hubRead = q.hubArt, q.hubRead
		} else if names, err := a.hub.posterNames(ctx, t.ID); err == nil {
			hubArt, hubRead = names, true
		}
		sig = signature(file, q, lay)
	}
	c := a.st.chosen(t.ID)
	// A check never redraws a poster on a guess. One picked by hand is saved
	// all the same, and so is a title's first: the next check completes them.
	hold := art == "poster" && !force && tripOf(ctx) == nil && c.Poster == file
	if q.unsure != "" {
		if hold {
			return false, &unsureError{q.unsure}
		}
		log.Printf("%s: %s didn't answer, so its new poster may be missing badges; the next check looks again", t.Name, q.unsure)
	}
	// Where the title is in Plex, when Plex is set up and has it: every copy
	// (an HD and a 4K library, say) gets the picture.
	var plexKeys []string
	if a.plex.on() {
		plexKeys, _ = a.plex.findAll(ctx, t)
	}
	inPlex := len(plexKeys) > 0
	// A title in Plex more than once gets the same picture on each copy (or
	// the one picked for that version), with each copy's own file on its
	// badges (4K on the 4K copy, 1080p on the HD one). plexWant says what
	// Plex as a whole should then have.
	copies, plexWant, known := a.copyPlan(ctx, t, art, plexKeys, q, lay, file, sig, c.PlexOwn)
	// Plex didn't say what one of its copies is like: only Plex waits then.
	plexLater := hold && !known
	if plexLater {
		if c.Adopt {
			return false, &unsureError{"Plex"}
		}
		plexWant = c.PlexSig
	}
	// A poster brought over from the Postarr app is in Plex already: only
	// HolyArrs needs it, and Plex's copy stays until something changes.
	adopt := art == "poster" && !force && c.Adopt && c.Poster == file
	// HolyArrs puts its own poster back now and then, when it refreshes a
	// title's details. The name it shows the poster under says whether it is
	// still the one sent from here; if not, HolyArrs gets this one again.
	// Plex and the other servers keep theirs: HolyArrs' refresh doesn't reach them.
	// Plex can swap a poster too, when it refreshes an item whose poster isn't
	// locked; it is sent again then.
	plexSwapped := false
	if art == "poster" && inPlex && !force && !adopt && c.Poster == file && c.PlexSig == plexWant {
		plexSwapped = a.plexSwapped(ctx, t, plexKeys, c)
	}
	swapped := false
	if hubRead && len(hubArt) == 0 {
		a.hubUnmatched(t)
	}
	if art == "poster" && hubRead && c.Poster == file && c.Sig == sig {
		switch c.Hub {
		case "-": // HolyArrs doesn't say, so there is nothing to compare
		case "": // sent before the name was kept: once more, to learn it
			swapped = len(hubArt) > 0
		default: // details that name no picture at all say nothing either way
			swapped = len(hubArt) > 0 && !slices.Contains(hubArt, c.Hub)
		}
		// With "Keep pictures the same" on, HolyArrs shows Plex's copy of the
		// poster sent there from here: the same picture, filed under another
		// name. That is kept, and its name learnt, rather than sent over.
		// Every copy in Plex has this poster, so HolyArrs' may come from any.
		if swapped && inPlex && !plexSwapped && !adopt && c.PlexSig == plexWant {
			for _, key := range plexKeys {
				name, err := a.plex.copyName(ctx, key)
				if err != nil {
					log.Printf("%s: could not read Plex's copy of the poster (item %s): %v", t.Name, key, err)
				} else if slices.Contains(hubArt, name) {
					a.st.setHub(t.ID, name)
					swapped = false
					break
				}
			}
		}
		if swapped && c.Hub != "" {
			log.Printf("%s: HolyArrs had put another poster on it; sending this one again", t.Name)
		}
	}
	toHub := force || art != "poster" || c.Poster != file || c.Sig != sig || swapped
	toPlex := inPlex && !adopt && !plexLater && (force || art != "poster" || c.Poster != file || c.PlexSig != plexWant || plexSwapped)
	// The other media servers that have the title and not yet this picture.
	var others []dest
	for _, s := range a.serversOn() {
		if item, _ := s.find(ctx, t); item != "" && (force || art != "poster" || c.Poster != file || c.Sent[s.id()] != sig) {
			others = append(others, dest{s, item})
		}
	}
	if !toHub && !toPlex && len(others) == 0 {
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
		base, err := a.grab(ctx, size, file, 20<<20)
		var pic []byte
		if err == nil {
			pic, err = addBadges(base, q, lay, art == "poster")
		}
		var hubName string
		if err == nil && toHub {
			// HolyArrs gets a copy small enough for it; Plex gets the full one.
			var forHub []byte
			if forHub, err = fitBytes(pic, hubBytes); err == nil {
				err = a.hub.setArtwork(ctx, t.ID, art, forHub)
				hubName = hubArtName(forHub)
			}
		}
		if err != nil {
			last = err
			continue
		}
		// Plex comes second and never undoes the first: a poster that could
		// not be sent to Plex is tried again at the next check.
		plexSig := c.PlexSig
		var where []string
		if adopt {
			plexSig = plexWant
		}
		if toHub {
			where = append(where, "HolyArrs")
		}
		// Plex counts as having it only when every copy does; otherwise all
		// are sent again at the next check. A copy that has what it should
		// (one with a poster of its own, when the title's poster changes) is
		// left as it is.
		marks := make([]string, len(plexKeys))
		if was := strings.Fields(c.PlexMark); len(was) == len(plexKeys) {
			copy(marks, was)
		}
		if toPlex {
			plexSig = plexWant
			oldSigs := strings.Split(c.PlexSig, "+")
			// One signature for a title in Plex more than once: every copy has that.
			if len(oldSigs) == 1 && len(plexKeys) > 1 {
				for len(oldSigs) < len(plexKeys) {
					oldSigs = append(oldSigs, oldSigs[0])
				}
			}
			bases := map[string][]byte{file: base}
			sentAny := false
			for i, key := range plexKeys {
				forPlex := pic
				want := sig
				if copies != nil {
					want = copies[i].sig
				}
				if art == "poster" && !force && !plexSwapped && len(oldSigs) == len(plexKeys) && oldSigs[i] == want {
					continue // this copy has it already
				}
				if copies != nil {
					p := copies[i]
					b := bases[p.file]
					if b == nil {
						if b, err = a.grabEither(ctx, p.file, small); err != nil {
							log.Printf("%s: the poster for Plex item %s could not be fetched: %v", t.Name, key, err)
							tripOf(ctx).fail(plexID, whyMade)
							plexSig = ""
							continue
						}
						bases[p.file] = b
					}
					if forPlex, err = addBadges(b, p.q, lay, art == "poster"); err != nil {
						log.Printf("%s: the %s for Plex item %s could not be drawn: %v", t.Name, art, key, err)
						tripOf(ctx).fail(plexID, whyMade)
						plexSig = ""
						continue
					}
				}
				sc, stop := within(ctx, sendTime)
				mark, err := a.plex.upload(sc, key, art, forPlex)
				why := orLate(sc, whyFailed)
				stop()
				if err != nil {
					log.Printf("%s: the %s could not be sent to Plex (item %s): %v", t.Name, art, key, err)
					tripOf(ctx).fail(plexID, why)
					plexSig = ""
					if why == whyLate {
						break // the other copies would only keep the page waiting
					}
					continue
				}
				marks[i], sentAny = mark, true
			}
			if sentAny {
				where = append(where, "Plex")
			}
		}
		a.st.choose(t.ID, art, file, auto, sig, plexSig)
		if toPlex && art == "poster" {
			a.st.setPlexMark(t.ID, joinMarks(marks, len(plexKeys)))
		}
		if toPlex && !toHub && len(others) == 0 && !slices.Contains(where, "Plex") {
			return false, nil // every copy in Plex had what it should
		}
		if toHub && art == "poster" {
			a.st.setHub(t.ID, a.confirmHub(ctx, t, hubName))
		}
		// The other servers come last and, like Plex, never undo what went
		// before: one that could not be reached is tried again at the next check.
		for _, d := range others {
			sc, stop := within(ctx, sendTime)
			err := d.s.upload(sc, d.item, art, pic)
			why := orLate(sc, whyFailed)
			stop()
			if err != nil {
				log.Printf("%s: the %s could not be sent to %s: %v", t.Name, art, d.s.label(), err)
				tripOf(ctx).fail(d.s.id(), why)
				continue
			}
			if art == "poster" {
				a.st.setSent(t.ID, d.s.id(), sig)
			} else {
				a.st.setBackSent(t.ID, d.s.id(), file)
			}
			where = append(where, d.s.label())
		}
		how := "picked by hand"
		if auto {
			how = "picked automatically"
		}
		if len(where) > 0 {
			log.Printf("%s: new %s saved to %s (%d KB, %d badges, %s)", t.Name, art, strings.Join(where, " and "), len(pic)/1024, len(plan(q, lay)), how)
		}
		return true, nil
	}
	return false, last
}

// confirmHub reads the title back from HolyArrs after a poster was sent and
// says what to keep for it: the poster's name when HolyArrs shows it, "-"
// when HolyArrs' details name no picture that could be matched (so a later
// check can't go round sending it again and again), and "" when HolyArrs
// couldn't be asked, so the next check finds out.
func (a *app) confirmHub(ctx context.Context, t title, name string) string {
	// What was remembered about the title is from before the poster changed.
	a.mu.Lock()
	delete(a.qcache, t.ID)
	a.mu.Unlock()
	if name == "" {
		return ""
	}
	names, err := a.hub.posterNames(ctx, t.ID)
	switch {
	case err != nil:
		return ""
	case slices.Contains(names, name):
		return name
	}
	a.hubUnmatched(t)
	return "-"
}

// copyPlan is what one copy of a title in Plex gets: its picture, the
// quality for its badges, and the signature of the two.
type copyPlan struct {
	file string
	q    quality
	sig  string
}

// copyPlan works out, for a title in Plex more than once, each copy's
// poster: the title's, or the one picked for that version (own), with
// HolyArrs' quality but the copy's own file on its badges. It also gives
// what Plex as a whole should have: sig for a title in Plex once (or whose
// copies would all be the same), and every copy's signature otherwise, so a
// copy whose file or picture changes is drawn again. The last answer is false
// when Plex didn't say what one of the copies' files is like.
func (a *app) copyPlan(ctx context.Context, t title, art string, keys []string, q quality, lay layout, file, sig string, own map[string]string) ([]copyPlan, string, bool) {
	if art != "poster" || len(keys) < 2 {
		return nil, sig, true
	}
	mine := false
	for _, key := range keys {
		if own[key] != "" {
			mine = true
		}
	}
	if !lay.any() && !mine {
		return nil, sig, true
	}
	known := true
	ctx, stop := within(ctx, askTime)
	defer stop()
	plan := make([]copyPlan, len(keys))
	sigs := make([]string, len(keys))
	for i, key := range keys {
		p := copyPlan{file: file, q: q}
		if f := own[key]; f != "" {
			p.file = f
		}
		if lay.any() {
			f, err := a.plex.fileQuality(ctx, key, t.Kind == "movie")
			switch {
			case err != nil:
				known = known && !plexSilent(err)
				log.Printf("%s: could not read the file details of Plex item %s: %v", t.Name, key, err)
			case f.Resolution > 0:
				p.q.Resolution, p.q.HDR, p.q.Audio, p.q.Atmos = f.Resolution, f.HDR, f.Audio, f.Atmos
			}
		}
		p.sig = signature(p.file, p.q, lay)
		plan[i], sigs[i] = p, p.sig
	}
	return plan, strings.Join(sigs, "+"), known
}

// grabEither gets a picture at its full size, or at a large fixed size when
// that fails (see draw).
func (a *app) grabEither(ctx context.Context, file, small string) ([]byte, error) {
	b, err := a.grab(ctx, "original", file, 20<<20)
	if err != nil {
		b, err = a.grab(ctx, small, file, 20<<20)
	}
	return b, err
}

// joinMarks keeps the addresses Plex shows a poster under, one per copy of
// the title in Plex. When any is missing none are kept, so the next check
// looks at every copy again.
func joinMarks(marks []string, want int) string {
	if len(marks) != want || slices.Contains(marks, "") {
		return ""
	}
	return strings.Join(marks, " ")
}

// plexSwapped says whether Plex has put another poster on any copy of a
// title that was given this title's poster from here. Plex gives a poster a
// new address when it changes, so the addresses in Plex's list are compared
// first; only when one differs from the one kept, or none are kept for these
// copies yet, is Plex asked whether the poster each uses is an uploaded one.
// Posters still in place are locked the first time, for ones sent before
// pictures were locked; a copy that never had it (one in a second library,
// before every copy was sent to) has Plex's own, and gets it.
func (a *app) plexSwapped(ctx context.Context, t title, keys []string, c choice) bool {
	was := strings.Fields(c.PlexMark)
	if len(was) == len(keys) {
		same := true
		for i, key := range keys {
			if cur := a.plex.mark(key); cur != "" && cur != was[i] {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}
	marks := make([]string, 0, len(keys))
	for _, key := range keys {
		up, mark, err := a.plex.usesUpload(ctx, key)
		if err != nil {
			log.Printf("%s: could not see which poster Plex item %s uses: %v", t.Name, key, err)
			return false // can't tell now; the next check asks again
		}
		if !up {
			log.Printf("%s: Plex had put another poster on it (item %s); sending this one again", t.Name, key)
			return true
		}
		// An uploaded poster on a copy with no record of being sent to (a
		// copy added since) may be an older one: it is sent again.
		if len(keys) > 1 && len(was) != len(keys) {
			log.Printf("%s: a copy in Plex (item %s) may not have this poster; sending it to every copy", t.Name, key)
			return true
		}
		if len(was) != len(keys) {
			it, err := a.plex.meta(ctx, key)
			if err == nil {
				err = a.plex.lock(ctx, it, "poster")
			}
			if err != nil {
				log.Printf("%s: its poster in Plex (item %s) could not be locked: %v", t.Name, key, err)
				return false // the next check tries again
			}
		}
		marks = append(marks, mark)
	}
	a.st.setPlexMark(t.ID, joinMarks(marks, len(keys)))
	return false
}

// hubUnmatched says, once, that HolyArrs' details don't show a poster's name.
func (a *app) hubUnmatched(t title) {
	a.hubOnce.Do(func() {
		log.Printf("HolyArrs does not say which poster a title has in a way this plugin can match, so a poster HolyArrs puts back on its own is not noticed (first seen on %s)", t.Name)
	})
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
			pc, stop := within(ctx, askTime)
			f, err := a.plex.fileQuality(pc, key, t.Kind == "movie")
			stop()
			if err == nil {
				q.Resolution, q.HDR, q.Audio, q.Atmos = f.Resolution, f.HDR, f.Audio, f.Atmos
			} else {
				if plexSilent(err) {
					q.unsure = "Plex"
				}
				log.Printf("%s: could not read its file quality from Plex: %v", t.Name, err)
			}
		}
	}
	a.enrich(ctx, t, &q)
	a.mu.Lock()
	if len(a.qcache) > 500 {
		a.qcache = map[int64]qEntry{}
	}
	at := time.Now()
	if q.unsure != "" {
		at = at.Add(-100 * time.Second) // asked again in 20 seconds, not two minutes
	}
	a.qcache[t.ID] = qEntry{q, at}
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

// plexID is the name Plex goes by where servers are told apart by id.
const plexID = "plex"

// seasonServers says whether any media server that takes season posters is set up.
func (a *app) seasonServers() bool {
	return a.plex.on() || len(a.serversOn()) > 0
}

// seasonItems lists a show's seasons in every media server that has the
// show: season number -> server id -> the season's item there. A server that
// can't be asked right now is left out, unless none could be asked at all.
func (a *app) seasonItems(ctx context.Context, t title) (map[int]map[string]string, error) {
	if t.Kind == "movie" {
		return nil, nil
	}
	type reply struct {
		id, name string
		seasons  map[int]string
		err      error
	}
	// All are asked at once, so one that never answers can't use up the time
	// the others have. The replies keep the servers' order.
	var asks []func() reply
	add := func(id, name string, find func(context.Context, title) (string, error), list func(context.Context, string) (map[int]string, error)) {
		asks = append(asks, func() reply {
			show, err := find(ctx, t)
			if err != nil || show == "" {
				return reply{id, name, nil, err}
			}
			sc, stop := within(ctx, askTime)
			defer stop()
			ss, err := list(sc, show)
			if err != nil {
				tripOf(ctx).fail(id, orLate(sc, whySilent))
			}
			return reply{id, name, ss, err}
		})
	}
	if a.plex.on() {
		add(plexID, "", a.plex.find, a.plex.seasons)
	}
	for _, s := range a.serversOn() {
		add(s.id(), s.label(), s.find, s.seasons)
	}
	replies := make([]reply, len(asks))
	var wg sync.WaitGroup
	for i, ask := range asks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = ask()
		}()
	}
	wg.Wait()
	out := map[int]map[string]string{}
	var first error
	asked := 0
	for _, r := range replies {
		if r.err != nil {
			if first == nil {
				first = r.err
			}
			if r.name != "" { // Plex has never been logged here
				log.Printf("%s: could not read its seasons from %s: %v", t.Name, r.name, r.err)
			}
			continue
		}
		asked++
		for n, item := range r.seasons {
			if out[n] == nil {
				out[n] = map[string]string{}
			}
			out[n][r.id] = item
		}
	}
	if asked == 0 && first != nil {
		return nil, first
	}
	return out, nil
}

// sendSeason draws one season's poster with the show's badges and gives it
// to each media server that has the season (items: server id -> item). It
// does nothing for a server that already has exactly this, unless forced.
// A problem with Plex doesn't keep it from the others, so it can be sent and
// give an error at once.
func (a *app) sendSeason(ctx context.Context, t title, n int, items map[string]string, p seasonPick, force bool) (bool, error) {
	lay := a.st.layout()
	var q quality
	if lay.any() {
		q = a.quality(ctx, t)
	}
	if q.unsure != "" && !force && (p.Sig != "" || len(p.Sent) > 0) {
		return false, &unsureError{q.unsure} // see draw
	}
	sig := signature(p.File, q, lay)
	plexKey := items[plexID]
	toPlex := plexKey != ""
	switch {
	case !toPlex:
	case p.Adopt && !force:
		// Brought over from the Postarr app: Plex has this season poster already.
		p.Sig, p.Adopt = sig, false
		a.st.setSeason(t.ID, n, p)
		toPlex = false
	case p.Sig == sig && !force:
		toPlex = false
	}
	var others []dest
	for _, s := range a.serversOn() {
		if item := items[s.id()]; item != "" && (force || p.Sent[s.id()] != sig) {
			others = append(others, dest{s, item})
		}
	}
	if !toPlex && len(others) == 0 {
		return false, nil
	}
	pic, err := a.grab(ctx, "original", p.File, 20<<20)
	if err == nil {
		pic, err = addBadges(pic, q, lay, true)
	}
	if err != nil {
		return false, fmt.Errorf("season %d: %w", n, err)
	}
	sent := false
	var plexErr error
	if toPlex {
		sc, stop := within(ctx, sendTime)
		if _, err := a.plex.upload(sc, plexKey, "poster", pic); err != nil {
			plexErr = fmt.Errorf("season %d: %w", n, err)
			tripOf(ctx).fail(plexID, orLate(sc, whyFailed))
		} else {
			p.Sig, p.Adopt = sig, false
			sent = true
		}
		stop()
	}
	for _, d := range others {
		sc, stop := within(ctx, sendTime)
		err := d.s.upload(sc, d.item, "poster", pic)
		why := orLate(sc, whyFailed)
		stop()
		if err != nil {
			log.Printf("%s: the season %d poster could not be sent to %s: %v", t.Name, n, d.s.label(), err)
			tripOf(ctx).fail(d.s.id(), why)
			continue
		}
		// A new map each time: the old one is shared with the store.
		now := map[string]string{d.s.id(): sig}
		for k, v := range p.Sent {
			if k != d.s.id() {
				now[k] = v
			}
		}
		p.Sent = now
		sent = true
	}
	if sent {
		a.st.setSeason(t.ID, n, p)
	}
	return sent, plexErr
}

// drawSeason saves one season poster the owner (or, with auto, Postarr) chose.
func (a *app) drawSeason(ctx context.Context, t title, n int, file string, auto bool) error {
	seasons, err := a.seasonItems(ctx, t)
	if err != nil {
		return err
	}
	items := seasons[n]
	if len(items) == 0 {
		return errors.New("no media server that could be asked has that season of this show")
	}
	r := tripOf(ctx)
	if a.plex.on() && items[plexID] == "" {
		r.fail(plexID, whySeason)
	}
	for _, s := range a.serversOn() {
		if items[s.id()] == "" {
			r.fail(s.id(), whySeason)
		}
	}
	sent, err := a.sendSeason(ctx, t, n, items, seasonPick{File: file, Hand: !auto, Pref: a.seasonPref()}, true)
	if sent && err != nil {
		log.Printf("%s: %v", t.Name, err) // some have it; the page names the one that doesn't
		err = nil
	}
	if err == nil && !sent {
		err = fmt.Errorf("season %d: the poster could not be sent to any media server", n)
	}
	if err == nil {
		log.Printf("%s: season %d poster sent", t.Name, n)
	}
	return err
}

// syncSeasons gives each of a show's seasons its own poster, with the show's
// badges, in every media server that has the season. HolyArrs has no season
// posters, so these go to the media servers only.
// Season posters picked by hand are kept, and only redrawn when badges change.
// With pick unset (automatic mode off) no season gets a new poster chosen;
// the ones already sent are only kept in step with the badges.
func (a *app) syncSeasons(ctx context.Context, t title, pick bool) (int, error) {
	if t.TMDB == 0 || !a.seasonServers() || (!pick && len(a.st.chosen(t.ID).Seasons) == 0) {
		return 0, nil
	}
	seasons, err := a.seasonItems(ctx, t)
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
		if sent {
			done++
		}
		if err != nil {
			return done, err
		}
	}
	if done > 0 {
		to := "the media servers"
		if len(a.serversOn()) == 0 {
			to = "Plex"
		}
		log.Printf("%s: %d season posters sent to %s", t.Name, done, to)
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
	if err == nil {
		sent, berr := a.syncBackdrop(ctx, t)
		changed, err = changed || sent, berr
	}
	return changed, err
}

// syncBackdrop gives the background picked for a title to each media server
// other than Plex (Emby, Jellyfin) that has the title but not that
// background, such as one set up after the background was picked. HolyArrs
// and Plex got it when it was picked.
func (a *app) syncBackdrop(ctx context.Context, t title) (bool, error) {
	c := a.st.chosen(t.ID)
	if c.Backdrop == "" {
		return false, nil
	}
	var others []dest
	for _, s := range a.serversOn() {
		if c.BackSent[s.id()] == c.Backdrop {
			continue
		}
		if item, _ := s.find(ctx, t); item != "" {
			others = append(others, dest{s, item})
		}
	}
	if len(others) == 0 {
		return false, nil
	}
	// Made the same way as when the background was picked (see draw).
	var pic []byte
	var err error
	for _, size := range []string{"original", "w1280"} {
		pic, err = a.grab(ctx, size, c.Backdrop, 20<<20)
		if err == nil {
			pic, err = addBadges(pic, quality{}, a.st.layout(), false)
		}
		if err == nil {
			break
		}
	}
	if err != nil {
		return false, fmt.Errorf("its background: %w", err)
	}
	var where []string
	for _, d := range others {
		if err := d.s.upload(ctx, d.item, "backdrop", pic); err != nil {
			log.Printf("%s: the background could not be sent to %s: %v", t.Name, d.s.label(), err)
			continue
		}
		a.st.setBackSent(t.ID, d.s.id(), c.Backdrop)
		where = append(where, d.s.label())
	}
	if len(where) == 0 {
		return false, nil
	}
	log.Printf("%s: background sent to %s", t.Name, strings.Join(where, " and "))
	return true, nil
}

// runState is how the current or last run went, for the page.
type runState struct {
	Running bool      `json:"running"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
	Changed int       `json:"changed"`
	Failed  int       `json:"failed"`
	Last    string    `json:"last,omitempty"` // the last problem, in words
	Now     string    `json:"now,omitempty"`  // the title being looked at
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
	if only == nil {
		for _, s := range a.serversOn() {
			_ = s.load(ctx, true)
		}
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
	if only == nil {
		log.Printf("library check started: %d titles to look at", len(todo))
	}
	defer func() {
		a.mu.Lock()
		a.state.Now = ""
		a.mu.Unlock()
	}()
	left := map[string]int{} // titles left as they are, by who didn't answer
	for _, t := range todo {
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		a.state.Now = t.Name
		a.mu.Unlock()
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
		var un *unsureError
		if errors.As(err, &un) {
			// Said once; the count at the end covers the rest.
			if left[un.who]++; left[un.who] == 1 {
				log.Printf("%s: %v", t.Name, err)
			}
		} else if errors.Is(err, errNoPoster) {
			log.Printf("%s: no poster found to use", t.Name)
		} else if err != nil {
			log.Printf("%s: %v", t.Name, err)
		}
		// HolyArrs allows a plugin about 600 calls a minute; a title takes
		// three or four, so this keeps a long run well inside that.
		pause := 500 * time.Millisecond
		if err != nil && un == nil {
			pause = 3 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
	for who, n := range left {
		if n > 1 {
			log.Printf("%d titles were left as they are because %s didn't answer; the next check looks again", n, who)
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
			// A big library can take longer to check than the time between
			// checks; one still going is enough, rather than another queued
			// straight after it, and the next tick comes round soon enough.
			if a.st.auto() && !a.run().Running {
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

// drawVersion gives one version of a title in Plex (the Plex item key) a
// poster of its own, or, with file "", gives it back the title's poster.
// Only that version in Plex changes; HolyArrs, Emby and Jellyfin keep the
// title's poster.
func (a *app) drawVersion(ctx context.Context, t title, key, file string) error {
	if !a.plex.on() {
		return errors.New("Plex is not set up")
	}
	keys, err := a.plex.findAll(ctx, t)
	if err != nil {
		return err
	}
	if len(keys) < 2 || !slices.Contains(keys, key) {
		return errors.New("Plex does not have that version of this title (any more)")
	}
	c := a.st.chosen(t.ID)
	if c.Poster == "" {
		return errors.New("pick a poster for all versions first")
	}
	a.st.setPlexOwn(t.ID, key, file)
	if _, err := a.draw(ctx, t, "poster", c.Poster, c.Auto, false); err != nil {
		return err
	}
	if c := a.st.chosen(t.ID); c.PlexSig == "" {
		return errors.New("Plex did not take the poster; it is tried again at the next check")
	}
	what := "its own poster"
	if file == "" {
		what = "the title's poster again"
	}
	log.Printf("%s: the version in %s (Plex item %s) now has %s", t.Name, a.plex.libraryOf(key), key, what)
	return nil
}

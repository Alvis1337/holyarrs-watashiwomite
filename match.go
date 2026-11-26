package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Match is where a MAL entry lands in HolyArrs.
type Match struct {
	Kind   string `json:"kind"`             // show or movie
	ID     string `json:"id"`               // tvdb:123, tmdb:123 or imdb:tt123, as HolyArrs takes it
	Name   string `json:"name"`             // the name HolyArrs knows it by
	Season int    `json:"season,omitempty"` // the show season this entry is; 0 when unknown
	Source string `json:"source"`           // override, mapping or lookup
	Score  int    `json:"score,omitempty"`  // name likeness for lookups, 0-100
	TVDB   int    `json:"tvdb,omitempty"`
	TMDB   int    `json:"tmdb,omitempty"`
	IMDb   string `json:"imdb,omitempty"`
}

// Override is a match the owner picked by hand on the page.
type Override struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Season int    `json:"season,omitempty"`
}

// isMovie says whether a MAL entry should be a HolyArrs movie.
func isMovie(e MALEntry, mp Mapping, ok bool) bool {
	if ok && mp.Type == "MOVIE" {
		return true
	}
	return e.MediaType == "movie"
}

// Matcher finds HolyArrs ids for MAL entries.
type Matcher struct {
	maps *Mappings
	ha   *HA
	// lookups made during one sync, so a show shared by several entries or
	// people is looked up once.
	cache map[string][]Lookup
}

func newMatcher(maps *Mappings, ha *HA) *Matcher {
	return &Matcher{maps: maps, ha: ha, cache: map[string][]Lookup{}}
}

const lookupPass = 85 // the app's threshold: names at least this alike

func (m *Matcher) Match(ctx context.Context, e MALEntry, ov *Override) (*Match, error) {
	if ov != nil && ov.ID != "" {
		mt := &Match{Kind: ov.Kind, ID: ov.ID, Name: ov.Name, Season: ov.Season, Source: "override"}
		fillIDs(mt)
		return mt, nil
	}
	mp, ok := m.maps.Get(e.ID)
	movie := isMovie(e, mp, ok)
	if ok {
		switch {
		case movie && mp.TMDBMovie > 0:
			return &Match{Kind: "movie", ID: fmt.Sprintf("tmdb:%d", mp.TMDBMovie), Name: e.Title, Source: "mapping", TMDB: mp.TMDBMovie, IMDb: mp.IMDb}, nil
		case !movie && mp.TVDB > 0:
			return &Match{Kind: "show", ID: fmt.Sprintf("tvdb:%d", mp.TVDB), Name: e.Title, Season: mp.Season(), Source: "mapping", TVDB: mp.TVDB, TMDB: mp.TMDBTV, IMDb: mp.IMDb}, nil
		case !movie && mp.TMDBTV > 0:
			return &Match{Kind: "show", ID: fmt.Sprintf("tmdb:%d", mp.TMDBTV), Name: e.Title, Season: mp.Season(), Source: "mapping", TMDB: mp.TMDBTV, IMDb: mp.IMDb}, nil
		}
	}
	if m.ha == nil {
		return nil, nil
	}
	kind := "show"
	if movie {
		kind = "movie"
	}
	cands, err := m.Candidates(ctx, kind, e.Title)
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 && e.English != "" && e.English != e.Title {
		if cands, err = m.Candidates(ctx, kind, e.English); err != nil {
			return nil, err
		}
	}
	best, score := bestLookup(e, cands)
	if best == nil || score < lookupPass {
		return nil, nil
	}
	mt := &Match{Kind: kind, Name: best.Name, Source: "lookup", Score: score, IMDb: best.Ids.IMDb}
	mt.TVDB, _ = strconv.Atoi(best.Ids.TVDB)
	mt.TMDB, _ = strconv.Atoi(best.Ids.TMDB)
	switch {
	case kind == "show" && mt.TVDB > 0:
		mt.ID = "tvdb:" + best.Ids.TVDB
	case mt.TMDB > 0:
		mt.ID = "tmdb:" + best.Ids.TMDB
	case best.Ids.IMDb != "":
		mt.ID = "imdb:" + best.Ids.IMDb
	default:
		return nil, nil
	}
	return mt, nil
}

// Candidates looks a name up in HolyArrs (shows or movies).
func (m *Matcher) Candidates(ctx context.Context, kind, term string) ([]Lookup, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil, nil
	}
	k := kind + "\x00" + strings.ToLower(term)
	if v, ok := m.cache[k]; ok {
		return v, nil
	}
	var v []Lookup
	var err error
	if kind == "movie" {
		v, err = m.ha.LookupMovies(ctx, term)
	} else {
		v, err = m.ha.LookupShows(ctx, term)
	}
	if err != nil {
		return nil, err
	}
	m.cache[k] = v
	return v, nil
}

// bestLookup scores each candidate by its likeness to any of the entry's
// names, with a nudge for Japanese originals and the right year.
func bestLookup(e MALEntry, cands []Lookup) (*Lookup, int) {
	var best *Lookup
	bestScore := 0
	for i := range cands {
		c := &cands[i]
		s := 0
		for _, a := range e.Names() {
			for _, b := range append([]string{c.Name}, c.OtherNames...) {
				if v := similarity(a, b); v > s {
					s = v
				}
			}
		}
		if c.Language == "ja" {
			s += 3
		}
		if e.Year > 0 && c.Year > 0 {
			if d := e.Year - c.Year; d == 0 {
				s += 2
			} else if d > 2 || d < -2 {
				s -= 5
			}
		}
		if s > 100 {
			s = 100
		}
		if s > bestScore {
			best, bestScore = c, s
		}
	}
	return best, bestScore
}

func fillIDs(mt *Match) {
	k, v, ok := strings.Cut(mt.ID, ":")
	if !ok {
		return
	}
	n, _ := strconv.Atoi(v)
	switch k {
	case "tvdb":
		mt.TVDB = n
	case "tmdb":
		mt.TMDB = n
	case "imdb":
		mt.IMDb = v
	}
}

// normalize lowers a name and keeps letters and digits, one space apart, so
// "Re:ZERO -Starting Life-" and "re zero starting life" compare equal.
func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
		} else {
			space = true
		}
	}
	return b.String()
}

// similarity is 100 for equal names and falls with the edit distance, as the
// app's Levenshtein match did.
func similarity(a, b string) int {
	a, b = normalize(a), normalize(b)
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 100
	}
	ra, rb := []rune(a), []rune(b)
	n := len(ra)
	if len(rb) > n {
		n = len(rb)
	}
	return int(100 - float64(levenshtein(ra, rb))*100/float64(n))
}

func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// Library indexes HolyArrs titles by every id they carry.
type Library struct {
	titles []Title
	byKey  map[string]*Title
	byID   map[int64]*Title
}

func newLibrary(ts []Title) *Library {
	l := &Library{titles: ts, byKey: map[string]*Title{}, byID: map[int64]*Title{}}
	for i := range ts {
		t := &ts[i]
		l.byID[t.ID] = t
		if t.Kind != "show" && t.Kind != "movie" {
			continue
		}
		if t.Ids.TVDB != "" && t.Kind == "show" {
			l.byKey["tvdb:"+t.Ids.TVDB] = t
		}
		if t.Ids.TMDB != "" {
			l.byKey[t.Kind+":tmdb:"+t.Ids.TMDB] = t
		}
		if t.Ids.IMDb != "" {
			l.byKey[t.Kind+":imdb:"+t.Ids.IMDb] = t
		}
	}
	return l
}

// Find is the Library title a match points at: by id first, then by a name
// at least 92 alike (the app's fuzzy fallback, a little stricter).
func (l *Library) Find(mt *Match, e MALEntry) *Title {
	if mt == nil {
		return nil
	}
	keys := []string{}
	if mt.Kind == "show" && mt.TVDB > 0 {
		keys = append(keys, fmt.Sprintf("tvdb:%d", mt.TVDB))
	}
	if mt.TMDB > 0 {
		keys = append(keys, fmt.Sprintf("%s:tmdb:%d", mt.Kind, mt.TMDB))
	}
	if mt.IMDb != "" && mt.Kind == "movie" { // a show's IMDb id is shared by its seasons' entries, fine; movies' by a series, not fine
		keys = append(keys, mt.Kind+":imdb:"+mt.IMDb)
	}
	for _, k := range keys {
		if t := l.byKey[k]; t != nil {
			return t
		}
	}
	for i := range l.titles {
		t := &l.titles[i]
		if t.Kind != mt.Kind {
			continue
		}
		for _, a := range append([]string{mt.Name}, e.Names()...) {
			for _, b := range append([]string{t.Name}, t.OtherNames...) {
				if similarity(a, b) >= 92 {
					return t
				}
			}
		}
	}
	return nil
}

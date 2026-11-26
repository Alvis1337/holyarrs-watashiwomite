package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Rows in the shapes anime-list-full.json really uses.
const sampleMappings = `[
 {"type":"TV","mal_id":16498,"themoviedb_id":{"tv":1429},"tvdb_id":267440,"imdb_id":["tt2560140"],"season":{"tvdb":1,"tmdb":1}},
 {"type":"TV","mal_id":25777,"themoviedb_id":{"tv":1429},"tvdb_id":267440,"imdb_id":["tt2560140"],"season":{"tvdb":2,"tmdb":2}},
 {"type":"MOVIE","mal_id":32281,"themoviedb_id":{"movie":[372058]},"imdb_id":["tt5311514"]},
 {"type":"OVA","mal_id":999,"tvdb_id":"12345","themoviedb_id":777},
 {"type":"TV","anidb_id":1}
]`

func TestParseMappings(t *testing.T) {
	idx, err := parseMappings([]byte(sampleMappings))
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 4 {
		t.Fatalf("want 4 rows with a MAL id, got %d", len(idx))
	}
	if m := idx[25777]; m.TVDB != 267440 || m.Season() != 2 || m.TMDBTV != 1429 || m.IMDb != "tt2560140" {
		t.Errorf("season 2: %+v", m)
	}
	if m := idx[32281]; m.TMDBMovie != 372058 || m.Type != "MOVIE" {
		t.Errorf("movie: %+v", m)
	}
	if m := idx[999]; m.TVDB != 12345 || m.TMDBTV != 777 {
		t.Errorf("loose shapes: %+v", m)
	}
	mp := newMappings(t.TempDir())
	mp.set(idx, time.Now())
	if got := mp.ByIDs("show", 1429, 267440); len(got) != 2 || got[0] != 16498 || got[1] != 25777 {
		t.Errorf("by tvdb, seasons in order: %v", got)
	}
	if got := mp.ByIDs("movie", 372058, 0); len(got) != 1 || got[0] != 32281 {
		t.Errorf("by tmdb movie: %v", got)
	}
}

func TestSimilarity(t *testing.T) {
	cases := []struct {
		a, b string
		min  int
		max  int
	}{
		{"Re:ZERO -Starting Life in Another World-", "Re:ZERO − Starting Life in Another World", 100, 100},
		{"Attack on Titan", "attack on titan", 100, 100},
		{"Shingeki no Kyojin", "Attack on Titan", 0, 40},
		{"Hyouka", "Hyoka", 80, 99},
		{"", "x", 0, 0},
	}
	for _, c := range cases {
		if s := similarity(c.a, c.b); s < c.min || s > c.max {
			t.Errorf("similarity(%q, %q) = %d, want %d..%d", c.a, c.b, s, c.min, c.max)
		}
	}
}

func TestSkipAndMonitor(t *testing.T) {
	p := defaultPrefs()
	p.SkipOVAs = true
	for typ, skip := range map[string]bool{"tv": false, "ona": false, "ova": true, "special": true, "movie": false, "music": true} {
		if got := skipReason(MALEntry{MediaType: typ}, p) != ""; got != skip {
			t.Errorf("%s skipped=%v, want %v", typ, got, skip)
		}
	}
	p.OnlyMain = true
	if skipReason(MALEntry{MediaType: "movie"}, p) == "" || skipReason(MALEntry{MediaType: "ona"}, p) != "" {
		t.Error("only main series keeps TV and ONA only")
	}
	p.ScoreMonitor, p.ScoreHigh, p.ScoreMed = true, 8, 6
	for score, want := range map[int]string{0: "all", 9: "all", 8: "all", 7: "future", 6: "future", 5: "none"} {
		if got := monitorFor(score, p); got != want {
			t.Errorf("score %d: %s, want %s", score, got, want)
		}
	}
	p.ScoreMonitor = false
	if monitorFor(2, p) != "all" {
		t.Error("score keeping off keeps everything")
	}
}

func TestSeasonOf(t *testing.T) {
	ss := []Season{{Number: 0, Aired: 3, InLibrary: 3}, {Number: 1, KeepUpToDate: true, Aired: 12, InLibrary: 12}, {Number: 2, Aired: 13, InLibrary: 4, Downloading: 2}}
	if keep, have, total, get := seasonOf(ss, 2); keep || have != 4 || total != 13 || get != 2 {
		t.Errorf("season 2: %v %d %d %d", keep, have, total, get)
	}
	if keep, have, total, _ := seasonOf(ss, 0); !keep || have != 16 || total != 25 {
		t.Errorf("whole show leaves specials out: %v %d %d", keep, have, total)
	}
	if keep, _, total, _ := seasonOf(ss, 9); keep || total != 0 {
		t.Error("a missing season is nothing")
	}
}

func TestCodeFrom(t *testing.T) {
	if c, err := codeFrom("http://localhost/?code=abc.DEF-123&state=s1", "s1"); err != nil || c != "abc.DEF-123" {
		t.Errorf("address: %q %v", c, err)
	}
	if c, err := codeFrom("  rawcode42 ", "s1"); err != nil || c != "rawcode42" {
		t.Errorf("bare code: %q %v", c, err)
	}
	if _, err := codeFrom("http://localhost/?code=x&state=old", "s1"); err == nil {
		t.Error("an old sign-in's address must be refused")
	}
	if _, err := codeFrom("http://localhost/?error=access_denied&code=", "s1"); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("MAL's error is shown: %v", err)
	}
	if _, err := codeFrom("", "s1"); err == nil {
		t.Error("empty is refused")
	}
}

func TestLibraryFind(t *testing.T) {
	lib := newLibrary([]Title{
		{ID: 1, Kind: "show", Name: "Attack on Titan", Ids: Ids{TVDB: "267440", TMDB: "1429"}},
		{ID: 2, Kind: "movie", Name: "Your Name.", Ids: Ids{TMDB: "372058"}},
		{ID: 3, Kind: "show", Name: "Hyouka", OtherNames: []string{"Hyoka: You can't escape"}},
		{ID: 4, Kind: "artist", Name: "Hyouka"},
	})
	if got := lib.Find(&Match{Kind: "show", TVDB: 267440}, MALEntry{}); got == nil || got.ID != 1 {
		t.Errorf("by tvdb: %+v", got)
	}
	if got := lib.Find(&Match{Kind: "show", TMDB: 1429}, MALEntry{}); got == nil || got.ID != 1 {
		t.Errorf("by tmdb: %+v", got)
	}
	if got := lib.Find(&Match{Kind: "movie", TMDB: 372058}, MALEntry{}); got == nil || got.ID != 2 {
		t.Errorf("movie by tmdb: %+v", got)
	}
	if got := lib.Find(&Match{Kind: "show", TMDB: 1429}, MALEntry{}); got.Kind != "show" {
		t.Error("a movie's tmdb id never matches a show")
	}
	if got := lib.Find(&Match{Kind: "show", Name: "Hyouka"}, MALEntry{Title: "Hyouka"}); got == nil || got.ID != 3 {
		t.Errorf("by name, shows only: %+v", got)
	}
	if got := lib.Find(&Match{Kind: "show", Name: "Something Else", TVDB: 1}, MALEntry{Title: "Something Else"}); got != nil {
		t.Errorf("no false match: %+v", got)
	}
}

func TestBestLookup(t *testing.T) {
	e := MALEntry{Title: "Shingeki no Kyojin", English: "Attack on Titan", Year: 2013}
	cands := []Lookup{
		{Name: "Attack on Titan Junior High", Year: 2015, Language: "ja"},
		{Name: "Attack on Titan", Year: 2013, Language: "ja", OtherNames: []string{"進撃の巨人"}},
	}
	best, score := bestLookup(e, cands)
	if best == nil || best.Name != "Attack on Titan" || score < lookupPass {
		t.Errorf("best %+v score %d", best, score)
	}
}

func TestCheckPrefs(t *testing.T) {
	p := Prefs{Statuses: []string{"watching", "bogus", "watching"}, ScoreHigh: 50, ScoreMed: 99, ShowFolder: -4}
	if err := checkPrefs(&p); err != nil {
		t.Fatal(err)
	}
	if len(p.Statuses) != 1 || p.ScoreHigh != 8 || p.ScoreMed != 6 || p.ShowFolder != 0 || len(p.FamilyStatuses) != 2 {
		t.Errorf("cleaned: %+v", p)
	}
	if err := checkPrefs(&Prefs{Statuses: []string{"nope"}}); err == nil {
		t.Error("no list at all is refused")
	}
}

func TestValidators(t *testing.T) {
	for id, ok := range map[string]bool{"tvdb:1": true, "tmdb:372058": true, "imdb:tt123": true, "imdb:123": false, "tvmaze:1": false, "tvdb:x": false, "tvdb:": false} {
		if validTitleID(id) != ok {
			t.Errorf("validTitleID(%q) != %v", id, ok)
		}
	}
	for u, ok := range map[string]bool{"Alvis1337": true, "a_b-c": true, "x": false, "has space": false, "a/b": false} {
		if validMALUser(u) != ok {
			t.Errorf("validMALUser(%q) != %v", u, ok)
		}
	}
}

// HolyArrs' own card rules (hooks/validate.go): plain text up to 200, no
// markup, at most 20 rows, links to a HolyArrs page only.
var linkRe = regexp.MustCompile(`^/[a-z0-9][a-z0-9/_\-?=&.]*$`)

func checkCardRules(t *testing.T, c Card) {
	t.Helper()
	if c.Title == "" || len([]rune(c.Title)) > 200 || strings.ContainsAny(c.Title, "<>") {
		t.Errorf("title %q", c.Title)
	}
	if len(c.Rows) > 20 {
		t.Errorf("%d rows", len(c.Rows))
	}
	for _, r := range c.Rows {
		for _, s := range []string{r.Text, r.Sub} {
			if len([]rune(s)) > 200 || strings.ContainsAny(s, "<>") {
				t.Errorf("row text %q", s)
			}
		}
		if r.Text == "" {
			t.Error("empty row text")
		}
		if r.Link != "" && !linkRe.MatchString(r.Link) {
			t.Errorf("link %q", r.Link)
		}
	}
	if _, err := json.Marshal(c); err != nil {
		t.Error(err)
	}
}

func TestWidgetCard(t *testing.T) {
	a := newApp(Config{DataDir: t.TempDir()})
	checkCardRules(t, a.widgetCard())
	long := strings.Repeat("<Long title> ", 40)
	a.update(func(s *State) {
		s.LastSync = time.Now().Add(-3 * time.Hour)
		for i := 0; i < 30; i++ {
			s.Entries = append(s.Entries, Entry{MAL: MALEntry{ID: i, Title: long}, Status: []string{StSynced, StNotFound, StError}[i%3]})
		}
		s.People[7] = &PersonState{Name: long, Entries: []Entry{{Status: StAsked}}}
		s.History = []History{{Who: "you", Added: 3}}
	})
	c := a.widgetCard()
	checkCardRules(t, c)
	if !strings.Contains(c.Rows[0].Text, "10 of 30") {
		t.Errorf("first row %q", c.Rows[0].Text)
	}
}

func TestCommandKey(t *testing.T) {
	a := newApp(Config{DataDir: t.TempDir()})
	ans := a.command(nil, nil, "wrongkey/1/ping/_")
	if !strings.Contains(string(ans.Body), "__wmStale") {
		t.Errorf("a wrong key says the page is stale: %s", ans.Body)
	}
	ans = a.command(nil, nil, a.nonce+"/5/ping/_")
	if string(ans.Body) != `window.__wmReply(5,{"ok":true,"data":"pong"});` {
		t.Errorf("ping: %s", ans.Body)
	}
	ans = a.command(nil, nil, a.nonce+"/6/nope/_")
	if !strings.Contains(string(ans.Body), `"ok":false`) {
		t.Errorf("unknown: %s", ans.Body)
	}
	if ans := a.command(nil, nil, a.nonce+"/7/prefs/!!!"); ans.Status != 404 {
		t.Error("bad base64 is refused")
	}
}

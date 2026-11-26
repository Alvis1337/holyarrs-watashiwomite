package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type call struct {
	Method, Path, ForUser string
	Body                  map[string]any
}

// fakeHolyArrs answers the routes a sync uses and records the changes.
type fakeHolyArrs struct {
	mu    sync.Mutex
	calls []call
	added []string // titles added, as JSON
}

// exact is the changes to one route.
func (f *fakeHolyArrs) exact(method, path string) []call {
	var out []call
	for _, c := range f.changes(method + " " + path) {
		if c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeHolyArrs) changes(prefix string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method != "GET" && strings.HasPrefix(c.Method+" "+c.Path, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeHolyArrs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, `{"error":"no"}`, 403)
		return
	}
	var body map[string]any
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.calls = append(f.calls, call{r.Method, r.URL.Path, r.Header.Get("X-Holyarrs-For-User"), body})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/titles":
		f.mu.Lock()
		more := strings.Join(f.added, "")
		f.mu.Unlock()
		io.WriteString(w, `{"titles":[{"id":1,"kind":"show","name":"Attack on Titan","ids":{"tvdb":"267440","tmdb":"1429"},"keep_up_to_date":true}`+more+`]}`)
	case "GET /api/v1/titles/1/seasons":
		io.WriteString(w, `{"seasons":[{"number":1,"keep_up_to_date":true,"aired":25,"in_library":25},{"number":2,"keep_up_to_date":false,"aired":12,"in_library":0}]}`)
	case "GET /api/v1/shows/lookup":
		if strings.Contains(r.URL.RawQuery, "Unmapped") {
			io.WriteString(w, `{"shows":[{"name":"Unmapped Show","year":2020,"original_language":"ja","ids":{"tvdb":"999","tmdb":"888"}},{"name":"Something else","ids":{"tvdb":"1"}}]}`)
			return
		}
		io.WriteString(w, `{"shows":[]}`)
	case "POST /api/v1/titles":
		id := strings.TrimPrefix(body["id"].(string), "tmdb:")
		f.mu.Lock()
		f.added = append(f.added, `,{"id":50,"kind":"movie","name":"Your Name.","ids":{"tmdb":"`+id+`"},"keep_up_to_date":true}`)
		f.mu.Unlock()
		io.WriteString(w, `{"job_id":1,"title":{"id":50}}`)
	case "POST /api/v1/shows":
		id := strings.TrimPrefix(body["id"].(string), "tvdb:")
		f.mu.Lock()
		f.added = append(f.added, `,{"id":51,"kind":"show","name":"Unmapped Show","ids":{"tvdb":"`+id+`"},"keep_up_to_date":true}`)
		f.mu.Unlock()
		io.WriteString(w, `{"job_id":2,"title":{"id":51}}`)
	case "GET /api/v1/plugin-hooks/links":
		io.WriteString(w, `{"links":[{"user_id":7,"external":"nick","created_at":"x"}]}`)
	case "GET /api/v1/plugin-hooks/users":
		io.WriteString(w, `{"users":[{"id":7,"name":"Nick"}]}`)
	case "POST /api/v1/asks":
		w.WriteHeader(201)
		io.WriteString(w, `{}`)
	default:
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/titles/") && strings.HasSuffix(r.URL.Path, "/seasons") {
			io.WriteString(w, `{"seasons":[{"number":1,"keep_up_to_date":true,"aired":12}]}`)
			return
		}
		if r.Method != "GET" {
			w.WriteHeader(204)
			return
		}
		http.Error(w, `{"error":"not here"}`, 404)
	}
}

func listJSON(entries ...string) string {
	return `{"data":[` + strings.Join(entries, ",") + `],"paging":{}}`
}

func malItem(id int, title, media string, status string, score int) string {
	b, _ := json.Marshal(map[string]any{
		"node":        map[string]any{"id": id, "title": title, "media_type": media, "num_episodes": 12, "main_picture": map[string]string{"medium": "https://cdn.myanimelist.net/x.jpg"}},
		"list_status": map[string]any{"status": status, "score": score, "num_episodes_watched": 3},
	})
	return string(b)
}

func TestSyncEndToEnd(t *testing.T) {
	ha := &fakeHolyArrs{}
	hs := httptest.NewServer(ha)
	defer hs.Close()
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/users/@me/animelist":
			if r.Header.Get("Authorization") != "Bearer malaccess" {
				http.Error(w, "{}", 401)
				return
			}
			io.WriteString(w, listJSON(
				malItem(25777, "Shingeki no Kyojin Season 2", "tv", "watching", 9),
				malItem(32281, "Kimi no Na wa.", "movie", "watching", 0),
				malItem(55555, "Unmapped Show", "tv", "watching", 0),
				malItem(66666, "Some OVA", "ova", "watching", 0),
				malItem(77777, "Planned", "tv", "plan_to_watch", 0),
			))
		case "/v2/users/nick/animelist":
			if r.Header.Get("X-MAL-CLIENT-ID") != "cid" {
				http.Error(w, "{}", 401)
				return
			}
			io.WriteString(w, listJSON(
				malItem(16498, "Shingeki no Kyojin", "tv", "watching", 0),
				malItem(32281, "Kimi no Na wa.", "movie", "plan_to_watch", 0),
				malItem(40000, "Family Only", "tv", "plan_to_watch", 0),
			))
		default:
			http.Error(w, "{}", 404)
		}
	}))
	defer ms.Close()
	oldAPI := malAPI
	malAPI = ms.URL + "/v2"
	defer func() { malAPI = oldAPI }()

	a := newApp(Config{DataDir: t.TempDir(), Target: hs.URL, Token: "tok", MALClientID: "cid"})
	a.mal.tok = &malToken{Access: "malaccess", Refresh: "r", Expires: time.Now().Add(time.Hour), User: "me"}
	idx, err := parseMappings([]byte(sampleMappings + ``))
	if err != nil {
		t.Fatal(err)
	}
	idx[40000] = Mapping{Type: "TV", TVDB: 4242, TVDBSeason: 1}
	a.maps.set(idx, time.Now())
	a.update(func(s *State) { s.Prefs.SkipOVAs = true })

	if err := a.RunAll(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if n := len(ha.changes("")); n != 0 {
		t.Fatalf("a preview changed %d things: %+v", n, ha.changes(""))
	}
	if a.preview == nil || a.preview.Summary.Added != 3 {
		t.Fatalf("preview should add 3 (season 2, the movie, the unmapped show): %+v", a.preview)
	}

	if err := a.RunAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	// Season 2 of the show already in the Library is turned on and searched.
	if c := ha.changes("PUT /api/v1/titles/1/seasons/2"); len(c) != 1 || c[0].Body["keep_up_to_date"] != true {
		t.Errorf("season 2 on: %+v", c)
	}
	if c := ha.changes("POST /api/v1/titles/1/search"); len(c) != 1 || c[0].Body["season"] != float64(2) {
		t.Errorf("season 2 searched: %+v", c)
	}
	// The movie by its mapped TMDB id.
	if c := ha.exact("POST", "/api/v1/titles"); len(c) != 1 || c[0].Body["id"] != "tmdb:372058" || c[0].Body["search_on_add"] != true {
		t.Errorf("movie add: %+v", c)
	}
	// The unmapped show by name, through HolyArrs' lookup, TVDB id preferred.
	adds := ha.exact("POST", "/api/v1/shows")
	if len(adds) != 1 || adds[0].Body["id"] != "tvdb:999" {
		t.Errorf("show add: %+v", adds)
	}
	// Family: AoT S1 is in the Library and kept, the movie was just added, so
	// only "Family Only" is asked for, as Nick, season 1.
	asks := ha.changes("POST /api/v1/asks")
	if len(asks) != 1 || asks[0].ForUser != "7" || asks[0].Body["id"] != "tvdb:4242" || asks[0].Body["kind"] != "show" {
		t.Fatalf("asks: %+v", asks)
	}
	if s, _ := asks[0].Body["seasons"].([]any); len(s) != 1 || s[0] != float64(1) {
		t.Errorf("asked seasons: %+v", asks[0].Body["seasons"])
	}
	var st State
	a.view(func(s *State) { st = *s })
	byStatus := map[string]int{}
	for _, e := range st.Entries {
		byStatus[e.Status]++
	}
	if byStatus[StSkipped] != 1 || byStatus[StAdded] != 2 || byStatus[StSynced] != 1 || len(st.Entries) != 4 {
		t.Errorf("entries: %v (plan_to_watch is not synced by default)", byStatus)
	}
	if len(st.ByPlugin) != 2 {
		t.Errorf("titles added by the plugin: %v", st.ByPlugin)
	}
	if len(st.History) != 2 || st.History[1].Who != "you" || st.History[0].Who != "Nick" || st.History[0].Asked != 1 {
		t.Errorf("history: %+v", st.History)
	}
	if c := ha.changes("POST /api/v1/plugin-hooks/notify"); len(c) != 1 {
		t.Errorf("one alert: %+v", c)
	}
	if c := ha.changes("PUT /api/v1/plugin-hooks/home-widget"); len(c) != 1 {
		t.Errorf("widget: %+v", c)
	}

	// A second sync asks nothing again.
	if err := a.RunAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if asks := ha.changes("POST /api/v1/asks"); len(asks) != 1 {
		t.Errorf("asked again: %d", len(asks))
	}

	// Removal only offers titles the plugin added that left every list.
	a.update(func(s *State) { s.ByPlugin[1] = 16498; s.Entries = nil; s.People = map[int64]*PersonState{} })
	a.forgetLibrary()
	cands, err := a.RemovalCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Errorf("removal candidates (the plugin's three titles, now on no list): %+v", cands)
	}
	if n, err := a.Remove(context.Background(), []int64{1, 12345}, false); err != nil || n != 1 {
		t.Errorf("removed %d, %v (12345 is not the plugin's)", n, err)
	}
	if c := ha.changes("POST /api/v1/titles/1/delete"); len(c) != 1 || c[0].Body["apply"] != true || c[0].Body["delete_files"] != false {
		t.Errorf("delete: %+v", c)
	}
}

func TestPageFiles(t *testing.T) {
	a := newApp(Config{DataDir: t.TempDir()})
	get := func(p string) pageAnswer {
		raw, _ := json.Marshal(map[string]string{"path": p})
		v, err := a.pageFile(context.Background(), context.Background(), Job{Op: "file", Payload: raw})
		if err != nil {
			t.Fatal(err)
		}
		return v.(pageAnswer)
	}
	idx := get("index.html")
	if idx.Status != 200 || !strings.Contains(string(idx.Body), a.nonce) || strings.Contains(string(idx.Body), "{{KEY}}") {
		t.Errorf("index carries the key")
	}
	if get("app.js").Status != 200 || get("app.css").Status != 200 || get("icon.svg").Status != 200 {
		t.Error("static files")
	}
	st := get("state/123.js")
	if st.Status != 200 || !strings.HasPrefix(string(st.Body), "window.__wmState({") {
		t.Errorf("state: %.80s", st.Body)
	}
	if get("../state.json").Status != 404 || get("web/app.js").Status != 404 || get("img/99.jpg").Status != 404 {
		t.Error("anything else is not found")
	}
	// The answer travels as JSON with the body in base64, as HolyArrs reads it.
	b, _ := json.Marshal(idx)
	var back struct {
		Status int    `json:"status"`
		Body   []byte `json:"body"`
	}
	if json.Unmarshal(b, &back) != nil || back.Status != 200 || len(back.Body) != len(idx.Body) {
		t.Error("answer encoding")
	}
}

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
	old   bool // HolyArrs 1.3.1: no links route for plugins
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
		if f.old {
			http.Error(w, `{"error":"plugins can't use this route"}`, 403)
			return
		}
		io.WriteString(w, `{"links":[{"user_id":7,"external":"nick","created_at":"x"}]}`)
	case "GET /api/v1/plugin-hooks/users":
		io.WriteString(w, `{"users":[{"id":7,"name":"Nick"}]}`)
	case "GET /api/v1/downloads/view":
		io.WriteString(w, `{"downloads":[{"id":900,"title_id":50},{"id":901,"title_id":51},{"id":0,"title_id":51},{"id":902,"title_id":1}]}`)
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

// bootOf reads the data a served page carries.
func bootOf(t *testing.T, body []byte) map[string]any {
	t.Helper()
	page := string(body)
	i := strings.Index(page, "window.__WM_BOOT = ")
	j := strings.Index(page[i:], ";</script>")
	if i < 0 || j < 0 {
		t.Fatalf("no boot data in the page")
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(page[i+len("window.__WM_BOOT = "):i+j]), &v); err != nil {
		t.Fatal(err)
	}
	return v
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
	arg := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	// A poster the dashboard shows, carried inside the page.
	a.update(func(s *State) { s.Entries = []Entry{{MAL: MALEntry{ID: 42, Title: "</script><b>x"}, Status: StSynced}} })
	_ = ensureDir(dataPath(a.cfg.DataDir, "thumbs"))
	_ = os.WriteFile(a.thumbPath(42), []byte{0xff, 0xd8, 0xff}, 0o600)

	idx := get("index.html")
	page := string(idx.Body)
	if idx.Status != 200 || strings.Contains(page, "{{") {
		t.Fatalf("index: %d", idx.Status)
	}
	// HolyArrs 1.3.1 lets the frame load nothing by address: everything inline.
	for _, bad := range []string{`src="app`, `href="app`, `src="img`, `src="icon`, `<script src`} {
		if strings.Contains(page, bad) {
			t.Errorf("the page loads a file: %s", bad)
		}
	}
	if strings.Count(page, "</script>") != 2 {
		t.Errorf("a title broke out of the script: %d closing tags", strings.Count(page, "</script>"))
	}
	boot := bootOf(t, idx.Body)
	if boot["key"] != a.nonce {
		t.Error("the key is in the page")
	}
	if th, _ := boot["thumbs"].(map[string]any); !strings.HasPrefix(th["42"].(string), "data:image/jpeg;base64,") {
		t.Errorf("poster inline: %v", boot["thumbs"])
	}

	v := bootOf(t, get("v/"+arg(map[string]any{"tab": "settings"})+".html").Body)
	if view, _ := v["view"].(map[string]any); view["tab"] != "settings" {
		t.Errorf("view kept: %v", v["view"])
	}
	if th, _ := v["thumbs"].(map[string]any); len(th) != 0 {
		t.Error("settings carries no posters")
	}

	r := bootOf(t, get("c/"+a.nonce+"/ping/_/_.html").Body)["result"].(map[string]any)
	if r["cmd"] != "ping" || r["ok"] != true || r["data"] != "pong" {
		t.Errorf("ping: %v", r)
	}
	r = bootOf(t, get("c/oldkey/sync/_/_.html").Body)["result"].(map[string]any)
	if r["ok"] == true || !strings.Contains(r["error"].(string), "restarted") {
		t.Errorf("an old key runs nothing: %v", r)
	}
	r = bootOf(t, get("c/"+a.nonce+"/prefs/!!!/_.html").Body)["result"].(map[string]any)
	if r["ok"] == true {
		t.Errorf("unreadable args: %v", r)
	}
	r = bootOf(t, get("c/"+a.nonce+"/prefs/"+arg(map[string]any{"statuses": []string{"completed"}})+"/_.html").Body)["result"].(map[string]any)
	if r["ok"] != true {
		t.Errorf("prefs: %v", r)
	}
	a.view(func(s *State) {
		if len(s.Prefs.Statuses) != 1 || s.Prefs.Statuses[0] != "completed" {
			t.Errorf("prefs saved: %v", s.Prefs.Statuses)
		}
	})
	for _, p := range []string{"app.js", "state/1.js", "img/42.jpg", "../state.json", "c/x.html"} {
		if get(p).Status != 404 {
			t.Errorf("%s should be not found", p)
		}
	}
}

// HolyArrs 1.3.1 has no links route: the person the owner picked is used.
func TestFamilyOn131(t *testing.T) {
	ha := &fakeHolyArrs{old: true}
	hs := httptest.NewServer(ha)
	defer hs.Close()
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/users/nick/animelist" {
			io.WriteString(w, listJSON(malItem(40000, "Family Only", "tv", "watching", 0)))
			return
		}
		http.Error(w, "{}", 404)
	}))
	defer ms.Close()
	oldAPI := malAPI
	malAPI = ms.URL + "/v2"
	defer func() { malAPI = oldAPI }()
	a := newApp(Config{DataDir: t.TempDir(), Target: hs.URL, Token: "tok", MALClientID: "cid"})
	a.maps.set(map[int]Mapping{40000: {Type: "TV", TVDB: 4242, TVDBSeason: 1}}, time.Now())
	if n, err := a.syncFamily(context.Background()); err != nil || n != 0 {
		t.Fatalf("nobody named yet: %d %v", n, err)
	}
	a.update(func(s *State) { s.Assigned[7] = Assignment{UserID: 7, Name: "Nick", MALUser: "nick"} })
	n, err := a.syncFamily(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("asked %d, %v", n, err)
	}
	if asks := ha.exact("POST", "/api/v1/asks"); len(asks) != 1 || asks[0].ForUser != "7" {
		t.Errorf("asks: %+v", asks)
	}
}

// Titles the plugin added are taken out once their anime leave the synced
// lists: downloads first, Completed kept, nothing when MAL answers empty.
func TestAutoRemove(t *testing.T) {
	ha := &fakeHolyArrs{}
	hs := httptest.NewServer(ha)
	defer hs.Close()
	var mu sync.Mutex
	owner := listJSON(
		malItem(32281, "Kimi no Na wa.", "movie", "watching", 0),
		malItem(55555, "Unmapped Show", "tv", "watching", 0),
	)
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v2/users/@me/animelist" {
			io.WriteString(w, owner)
			return
		}
		http.Error(w, "{}", 404)
	}))
	defer ms.Close()
	oldAPI := malAPI
	malAPI = ms.URL + "/v2"
	defer func() { malAPI = oldAPI }()
	a := newApp(Config{DataDir: t.TempDir(), Target: hs.URL, Token: "tok", MALClientID: "cid"})
	a.mal.tok = &malToken{Access: "a", Refresh: "r", Expires: time.Now().Add(time.Hour), User: "me"}
	idx, _ := parseMappings([]byte(sampleMappings))
	a.maps.set(idx, time.Now())
	a.update(func(s *State) { s.Prefs.FamilyOn = false })
	if err := a.RunAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if n := len(ha.exact("POST", "/api/v1/titles")) + len(ha.exact("POST", "/api/v1/shows")); n != 2 {
		t.Fatalf("first sync adds 2, added %d", n)
	}

	// An empty answer from MAL (an outage, say) removes nothing.
	mu.Lock()
	owner = listJSON()
	mu.Unlock()
	if err := a.RunAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if c := append(ha.exact("POST", "/api/v1/titles/50/delete"), ha.exact("POST", "/api/v1/titles/51/delete")...); len(c) != 0 {
		t.Fatalf("removed on an empty list: %+v", c)
	}

	// The movie is now Completed (kept); the show moved to Plan to watch (removed).
	mu.Lock()
	owner = listJSON(
		malItem(32281, "Kimi no Na wa.", "movie", "completed", 9),
		malItem(55555, "Unmapped Show", "tv", "plan_to_watch", 0),
	)
	mu.Unlock()
	if err := a.RunAll(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if a.preview == nil || len(a.preview.Removing) != 1 || a.preview.Removing[0].TitleID != 51 {
		t.Fatalf("preview shows one removal: %+v", a.preview)
	}
	if c := ha.changes("POST /api/v1/titles/51/delete"); len(c) != 0 {
		t.Fatal("a preview removed something")
	}
	if err := a.RunAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if c := ha.exact("POST", "/api/v1/downloads/901/remove"); len(c) != 1 || c[0].Body["delete_files"] != true || c[0].Body["search_again"] != false {
		t.Errorf("its download cancelled: %+v", c)
	}
	if c := ha.exact("POST", "/api/v1/downloads/900/remove"); len(c) != 0 {
		t.Error("the kept movie's download was touched")
	}
	if c := ha.exact("POST", "/api/v1/titles/51/delete"); len(c) != 1 || c[0].Body["delete_files"] != false {
		t.Errorf("show removed, files kept: %+v", c)
	}
	if c := ha.exact("POST", "/api/v1/titles/50/delete"); len(c) != 0 {
		t.Error("the Completed movie was removed")
	}
	if c := ha.exact("POST", "/api/v1/titles/1/delete"); len(c) != 0 {
		t.Error("a title the plugin did not add was removed")
	}
	var h History
	a.view(func(s *State) { h = s.History[0] })
	if h.Removed != 1 {
		t.Errorf("history: %+v", h)
	}
}

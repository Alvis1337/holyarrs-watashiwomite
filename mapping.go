package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"
)

// The community anime-lists project maps MAL ids to TVDB and TMDB ids,
// season by season (Fribb/anime-lists, built from anime-offline-database
// and Anime-Lists).
const mappingURL = "https://raw.githubusercontent.com/Fribb/anime-lists/master/anime-list-full.json"

// Mapping is where one MAL entry lives on TVDB and TMDB.
type Mapping struct {
	Type          string `json:"type,omitempty"` // TV, MOVIE, OVA, ONA, SPECIAL...
	TVDB          int    `json:"tvdb,omitempty"`
	TVDBSeason    int    `json:"tvdb_season,omitempty"` // 0 when unknown
	TMDBTV        int    `json:"tmdb_tv,omitempty"`
	TMDBSeason    int    `json:"tmdb_season,omitempty"`
	TMDBMovie     int    `json:"tmdb_movie,omitempty"`
	IMDb          string `json:"imdb,omitempty"`
	EpisodeOffset int    `json:"episode_offset,omitempty"`
}

// Season is the show season this entry is, preferring TVDB's numbering.
func (m Mapping) Season() int {
	if m.TVDBSeason > 0 {
		return m.TVDBSeason
	}
	return m.TMDBSeason
}

type Mappings struct {
	path string
	http *http.Client

	mu      sync.RWMutex
	byMAL   map[int]Mapping
	byTVDB  map[int][]int // reverse indexes, MAL ids sorted by season
	byTV    map[int][]int
	byMovie map[int][]int
	fetched time.Time
}

func newMappings(dir string) *Mappings {
	return &Mappings{path: dataPath(dir, "anime-list.json"), http: &http.Client{Timeout: 3 * time.Minute}}
}

func (m *Mappings) Get(malID int) (Mapping, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.byMAL[malID]
	return v, ok
}

func (m *Mappings) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.byMAL)
}

func (m *Mappings) Fetched() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fetched
}

// ByIDs finds the MAL entries of one HolyArrs title (for ratings and the
// title page section), first season first.
func (m *Mappings) ByIDs(kind string, tmdb, tvdb int) []int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if kind == "movie" {
		return m.byMovie[tmdb]
	}
	if tvdb > 0 && len(m.byTVDB[tvdb]) > 0 {
		return m.byTVDB[tvdb]
	}
	return m.byTV[tmdb]
}

// Load reads the kept copy, then fetches a new one when it is a week old or
// missing. A failed fetch keeps the old copy.
func (m *Mappings) Load(ctx context.Context) error {
	if st, err := os.Stat(m.path); err == nil {
		if b, err := os.ReadFile(m.path); err == nil {
			if idx, err := parseMappings(b); err == nil {
				m.set(idx, st.ModTime())
			}
		}
	}
	if m.Count() > 0 && time.Since(m.Fetched()) < 7*24*time.Hour {
		return nil
	}
	return m.Fetch(ctx)
}

func (m *Mappings) Fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", mappingURL, nil)
	if err != nil {
		return err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return fmt.Errorf("anime-lists: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("anime-lists: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	idx, err := parseMappings(b)
	if err != nil {
		return err
	}
	if len(idx) < 1000 {
		return errors.New("anime-lists: the list looks cut short; keeping the old one")
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		_ = os.Rename(tmp, m.path)
	}
	m.set(idx, time.Now())
	log.Printf("anime-lists: %d MAL entries mapped", len(idx))
	return nil
}

func (m *Mappings) set(idx map[int]Mapping, at time.Time) {
	tvdb, tv, movie := map[int][]int{}, map[int][]int{}, map[int][]int{}
	for mal, v := range idx {
		if v.TVDB > 0 {
			tvdb[v.TVDB] = append(tvdb[v.TVDB], mal)
		}
		if v.TMDBTV > 0 {
			tv[v.TMDBTV] = append(tv[v.TMDBTV], mal)
		}
		if v.TMDBMovie > 0 {
			movie[v.TMDBMovie] = append(movie[v.TMDBMovie], mal)
		}
	}
	for _, g := range []map[int][]int{tvdb, tv, movie} {
		for k, ids := range g {
			sort.Slice(ids, func(i, j int) bool {
				a, b := idx[ids[i]], idx[ids[j]]
				if a.Season() != b.Season() {
					return a.Season() < b.Season()
				}
				return ids[i] < ids[j]
			})
			g[k] = ids
		}
	}
	m.mu.Lock()
	m.byMAL, m.byTVDB, m.byTV, m.byMovie, m.fetched = idx, tvdb, tv, movie, at
	m.mu.Unlock()
}

// parseMappings reads anime-list-full.json. Its id fields come in a few
// shapes (a number, a list, or {"tv": n} / {"movie": [n]}), so each is read
// loosely.
func parseMappings(b []byte) (map[int]Mapping, error) {
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("anime-lists: %w", err)
	}
	out := make(map[int]Mapping, len(rows))
	for _, r := range rows {
		mal := firstInt(r["mal_id"])
		if mal <= 0 {
			continue
		}
		var mp Mapping
		_ = json.Unmarshal(r["type"], &mp.Type)
		mp.TVDB = firstInt(r["tvdb_id"])
		mp.EpisodeOffset = firstInt(r["episode_offset"])
		if raw, ok := r["themoviedb_id"]; ok {
			var obj map[string]json.RawMessage
			if json.Unmarshal(raw, &obj) == nil {
				mp.TMDBTV = firstInt(obj["tv"])
				mp.TMDBMovie = firstInt(obj["movie"])
			} else if n := firstInt(raw); n > 0 {
				if mp.Type == "MOVIE" {
					mp.TMDBMovie = n
				} else {
					mp.TMDBTV = n
				}
			}
		}
		if raw, ok := r["season"]; ok {
			var s map[string]json.RawMessage
			if json.Unmarshal(raw, &s) == nil {
				mp.TVDBSeason = firstInt(s["tvdb"])
				mp.TMDBSeason = firstInt(s["tmdb"])
			}
		}
		if raw, ok := r["imdb_id"]; ok {
			var one string
			var many []string
			if json.Unmarshal(raw, &one) == nil {
				mp.IMDb = one
			} else if json.Unmarshal(raw, &many) == nil && len(many) > 0 {
				mp.IMDb = many[0]
			}
		}
		out[mal] = mp
	}
	return out, nil
}

// firstInt reads a number, a numeric string, or the first of a list.
func firstInt(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return int(n)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		var v int
		if _, err := fmt.Sscan(s, &v); err == nil {
			return v
		}
		return 0
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
		return firstInt(list[0])
	}
	return 0
}

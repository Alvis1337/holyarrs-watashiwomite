package main

import (
	"sync"
	"time"
)

// Prefs are the choices made on the page (the app's Sync and Settings
// screens). Credentials and the schedule are plugin settings instead.
type Prefs struct {
	Statuses       []string `json:"statuses"`        // owner's MAL lists to sync
	FamilyOn       bool     `json:"family_on"`       // sync linked people's lists into requests
	FamilyStatuses []string `json:"family_statuses"` // their lists to read
	SkipOVAs       bool     `json:"skip_ovas"`
	SkipSpecials   bool     `json:"skip_specials"`
	SkipMovies     bool     `json:"skip_movies"`
	OnlyMain       bool     `json:"only_main"` // TV (and ONA) series only
	ScoreMonitor   bool     `json:"score_monitor"`
	ScoreHigh      int      `json:"score_high"`   // ≥: keep every episode up to date
	ScoreMed       int      `json:"score_med"`    // ≥: only episodes still to air; below: add, keep nothing
	ListSeasons    bool     `json:"list_seasons"` // keep only the seasons on the list up to date, not the whole show
	SearchOnAdd    bool     `json:"search_on_add"`
	ShowFolder     int64    `json:"show_folder"` // 0: HolyArrs' default
	MovieFolder    int64    `json:"movie_folder"`
	ShowRules      int64    `json:"show_rules"`
	MovieRules     int64    `json:"movie_rules"`
	Notify         bool     `json:"notify"`         // an Alert when a sync adds or asks
	AutoRemove     bool     `json:"auto_remove"`    // take out titles it added once they leave the synced lists
	KeepCompleted  bool     `json:"keep_completed"` // ...but not ones marked Completed on MAL
	RemoveFiles    bool     `json:"remove_files"`   // removed titles' imported files go to HolyArrs' holding folder
	V              int      `json:"v"`              // which defaults have been filled in
}

const prefsV = 2

func defaultPrefs() Prefs {
	return Prefs{
		Statuses: []string{"watching"}, FamilyOn: true, FamilyStatuses: []string{"watching", "plan_to_watch"},
		SkipSpecials: true, ScoreHigh: 8, ScoreMed: 6, ListSeasons: true, SearchOnAdd: true, Notify: true,
		AutoRemove: true, KeepCompleted: true, V: prefsV,
	}
}

// Sync results, as the app's SyncStatus.
const (
	StSynced   = "synced"    // in the Library
	StAdded    = "added"     // added by the last sync
	StPending  = "pending"   // a preview would add it
	StNotFound = "not_found" // no match
	StError    = "error"
	StSkipped  = "skipped" // filtered by type
	StAsked    = "asked"   // a linked person's: requested
	StLimit    = "limit"   // a linked person's: weekly limit reached, tried again next sync
)

// Entry is one MAL entry and what became of it.
type Entry struct {
	MAL       MALEntry `json:"mal"`
	Match     *Match   `json:"match,omitempty"`
	TitleID   int64    `json:"title_id,omitempty"`
	TitleName string   `json:"title_name,omitempty"`
	Status    string   `json:"status"`
	Message   string   `json:"message,omitempty"`
	Keep      bool     `json:"keep"`                // the title (or its season) is kept up to date
	Monitor   string   `json:"monitor,omitempty"`   // all, future or none: what score-based keeping chose
	Have      int      `json:"have,omitempty"`      // episodes of its season in the Library
	Total     int      `json:"total,omitempty"`     // episodes of its season HolyArrs knows
	Getting   int      `json:"getting,omitempty"`   // downloading now
	ByPlugin  bool     `json:"by_plugin,omitempty"` // Watashiwomite added the title
	Override  bool     `json:"override,omitempty"`
}

type History struct {
	At       time.Time `json:"at"`
	Who      string    `json:"who"` // "you" or a linked person's name
	Total    int       `json:"total"`
	Synced   int       `json:"synced"`
	Added    int       `json:"added"`
	Asked    int       `json:"asked"`
	NotFound int       `json:"not_found"`
	Errors   int       `json:"errors"`
	Skipped  int       `json:"skipped"`
	Seasons  int       `json:"seasons"` // seasons turned on for titles already in the Library
	Removed  int       `json:"removed"` // titles taken out because they left the lists
	Took     string    `json:"took"`
	Error    string    `json:"error,omitempty"`
}

// PersonState is one linked person: their MAL list and what was asked.
type PersonState struct {
	UserID   int64            `json:"user_id"`
	Name     string           `json:"name"`
	MALUser  string           `json:"mal_user"`
	LastSync time.Time        `json:"last_sync"`
	Error    string           `json:"error,omitempty"`
	Entries  []Entry          `json:"entries"`
	Asked    map[string]int64 `json:"asked"` // "mal id" -> unix time asked
}

// Assignment is a MAL user name the owner gave a HolyArrs person when making
// their code. HolyArrs 1.3.1 cannot tell a plugin who entered a code, so the
// plugin acts for the person named here (HolyArrs still refuses until that
// person has entered it).
type Assignment struct {
	UserID  int64     `json:"user_id"`
	Name    string    `json:"name"`
	MALUser string    `json:"mal_user"`
	Since   time.Time `json:"since"`
}

// PendingCode is a link code made for a person, until they enter it.
type PendingCode struct {
	MALUser string    `json:"mal_user"`
	For     string    `json:"for,omitempty"`
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

type ScoreCache struct {
	Mean  float64 `json:"mean"`
	Users int     `json:"users"`
	Title string  `json:"title,omitempty"`
	At    int64   `json:"at"`
}

// State is everything kept between runs, in state.json.
type State struct {
	Prefs     Prefs                  `json:"prefs"`
	Entries   []Entry                `json:"entries"`
	LastSync  time.Time              `json:"last_sync"`
	History   []History              `json:"history"`
	Overrides map[int]Override       `json:"overrides"`
	ByPlugin  map[int64]int          `json:"by_plugin"` // title id -> MAL id that added it
	People    map[int64]*PersonState `json:"people"`
	Assigned  map[int64]Assignment   `json:"assigned"`
	Codes     []PendingCode          `json:"codes"`
	Scores    map[int]ScoreCache     `json:"scores"`
}

const historyMax = 50

func (s *State) fill() {
	if s.Prefs.Statuses == nil {
		s.Prefs = defaultPrefs()
	}
	if s.Prefs.V < 2 { // settings saved before automatic removal existed
		s.Prefs.AutoRemove, s.Prefs.KeepCompleted, s.Prefs.V = true, true, prefsV
	}
	if s.Overrides == nil {
		s.Overrides = map[int]Override{}
	}
	if s.ByPlugin == nil {
		s.ByPlugin = map[int64]int{}
	}
	if s.People == nil {
		s.People = map[int64]*PersonState{}
	}
	if s.Assigned == nil {
		s.Assigned = map[int64]Assignment{}
	}
	if s.Scores == nil {
		s.Scores = map[int]ScoreCache{}
	}
}

func (s *State) addHistory(h History) {
	s.History = append([]History{h}, s.History...)
	if len(s.History) > historyMax {
		s.History = s.History[:historyMax]
	}
}

// Progress is a sync that is running, for the page.
type Progress struct {
	mu sync.Mutex
	ProgressView
}

// ProgressView is Progress without its lock, as the page reads it.
type ProgressView struct {
	Running bool      `json:"running"`
	Kind    string    `json:"kind"` // sync, preview, search, refresh, remove
	Note    string    `json:"note"`
	Done    int       `json:"done"`
	Of      int       `json:"of"`
	Started time.Time `json:"started"`
	Result  string    `json:"result,omitempty"` // the last finished run's one-line outcome
}

func (p *Progress) set(note string, done, of int) {
	p.mu.Lock()
	p.Note, p.Done, p.Of = note, done, of
	p.mu.Unlock()
}

func (p *Progress) snapshot() ProgressView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ProgressView
}

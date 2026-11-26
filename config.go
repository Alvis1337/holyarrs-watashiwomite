package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is what HolyArrs hands the plugin at start. Saving settings on the
// Plugins page restarts the plugin, so it is read once.
type Config struct {
	DataDir string
	Target  string // HolyArrs' own address
	Token   string // new on every start

	MALClientID     string
	MALClientSecret string
	MALRedirectURI  string
	SyncEvery       time.Duration // 0 = no scheduled syncs
}

func setting(key string) string {
	return strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_" + strings.ToUpper(key)))
}

func loadConfig() (Config, error) {
	c := Config{
		DataDir:         os.Getenv("HOLYARRS_PLUGIN_DATA"),
		Target:          strings.TrimRight(os.Getenv("HOLYARRS_PLUGIN_TARGET"), "/"),
		Token:           os.Getenv("HOLYARRS_PLUGIN_TOKEN"),
		MALClientID:     setting("mal_client_id"),
		MALClientSecret: setting("mal_client_secret"),
		MALRedirectURI:  setting("mal_redirect_uri"),
	}
	if c.DataDir == "" {
		return c, errors.New("HOLYARRS_PLUGIN_DATA is not set")
	}
	if c.MALRedirectURI == "" {
		c.MALRedirectURI = "http://localhost/"
	}
	hours := 6.0
	if v := setting("sync_every_hours"); v != "" {
		if h, err := strconv.ParseFloat(v, 64); err == nil && h >= 0 {
			hours = h
		}
	}
	if hours > 0 && hours < 1 {
		hours = 1 // MAL and the library are not worth reading more often
	}
	c.SyncEvery = time.Duration(hours * float64(time.Hour))
	return c, nil
}

// Connected says whether HolyArrs gave us an address and a key; without them
// (a local test run) only the MAL side works.
func (c Config) Connected() bool { return c.Target != "" && c.Token != "" }

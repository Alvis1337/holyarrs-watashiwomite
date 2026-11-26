// Watashiwomite for HolyArrs: MyAnimeList lists into the Library, and into
// requests for linked family members. See README.md.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

var version = "dev"

func main() {
	log.SetFlags(0) // HolyArrs stamps each line
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	if err := ensureDir(cfg.DataDir); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	a := newApp(cfg)
	log.Printf("watashiwomite %s starting (MAL %s, sync every %s)", version, signedState(a), cfg.SyncEvery)
	if !a.mal.Configured() {
		log.Printf("add your MAL Client ID in the plugin settings to begin")
	}

	var wg sync.WaitGroup
	run := func(f func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx) }()
	}
	run(a.saver)
	run(func(ctx context.Context) {
		if err := a.maps.Load(ctx); err != nil {
			log.Printf("mapping: %v (matching falls back to names)", err)
		}
	})
	run(a.scoreLoop)
	run(a.thumbLoop)
	if a.ha != nil {
		run(a.declarePages)
		run(func(ctx context.Context) {
			a.serveHook(ctx, "pages", func(jc context.Context, j Job) (any, error) { return a.pageFile(jc, ctx, j) })
		})
		run(func(ctx context.Context) { a.serveHook(ctx, "sections", a.section) })
		run(func(ctx context.Context) { a.serveHook(ctx, "metadata", a.ratings) })
		run(a.widgetLoop)
		run(a.metaLoop)
		run(a.scheduler)
	} else {
		log.Printf("no HolyArrs address: running without the Library (local test)")
	}
	<-ctx.Done()
	log.Printf("stopping")
	wg.Wait()
}

func signedState(a *App) string {
	if u := a.mal.SignedIn(); u != "" {
		return "signed in as " + u
	}
	return "not signed in"
}

// Command server is the whole application in one program: the command line and the server.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/app"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/cli"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/web"
)

func main() {
	if len(os.Args) > 1 && slices.Contains(cli.Commands, os.Args[1]) {
		os.Exit(cli.Main(os.Args[1:]))
	}
	demo := flag.Bool("demo", false, "load demo accounts and sample data into an empty database")
	flag.Parse()
	if flag.NArg() > 0 {
		os.Exit(cli.Main(flag.Args())) // an unknown word gets the help, not a server
	}
	cfg, err := platform.LoadConfig()
	if err != nil {
		log.Fatal(err)
	}
	cfg.Demo = *demo
	a, err := platform.New(cfg, app.Brand, web.FS)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Setup(ctx, a); err != nil {
		log.Fatal(err)
	}
	if err := a.EnsureAdmin(os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_PASSWORD")); err != nil {
		log.Fatal(err)
	}
	if *demo {
		if err := a.SeedDemo(app.Seed); err != nil {
			log.Fatal(err)
		}
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	over := make(chan struct{})
	go func() {
		defer close(over)
		<-ctx.Done()
		go app.Drain(8 * time.Second)
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if srv.Shutdown(c) != nil {
			_ = srv.Close()
		}
		app.Drain(8 * time.Second) // a request that is out may still get its answer
	}()
	slog.Info("listening", "url", cfg.BaseURL)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-over
	_ = a.DB.Close()
}

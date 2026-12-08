// Command jeva-demo serves the API of the wish dispatcher demo.
//
//	jeva-demo                                # serve on 127.0.0.1:8081
//	jeva-demo -static ../jeva/site/build     # also serve the site, for a local preview
//	jeva-demo -try                           # run the sample wishes and print the routes
//	jeva-demo -try "more money" "a nap"      # your own wishes
//
// It reads TYPESAFE_API_KEY from the environment or from the -env file
// (KEY=value lines). Without a key, the scripted model answers.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/demo"
	"github.com/jeva-lang/jeva-go/model/jev"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8081", "address to listen on")
	envFile := flag.String("env", ".env", "file with KEY=value lines; missing is fine")
	static := flag.String("static", "", "also serve this directory, such as the built site, for a local preview")
	model := flag.String("model", "jev-latest", "the Jev model")
	dailyCap := flag.Int("cap", 2000, "Jev requests per UTC day")
	perMinute := flag.Int("per-minute", 10, "wishes per visitor per minute")
	ipHeader := flag.String("ip-header", "", "header with the visitor's address, set by a trusted proxy, such as X-Real-IP")
	try := flag.Bool("try", false, "run wishes (the arguments, or the samples) and print the routes")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := loadEnv(*envFile); err != nil {
		log.Error("reading the env file", "err", err)
		os.Exit(1)
	}
	key := os.Getenv("TYPESAFE_API_KEY")
	if key == "" {
		log.Warn("TYPESAFE_API_KEY is not set: the scripted model answers every wish")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rt := jeva.New(jeva.Options{Logger: log})
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rt.Close(c)
	}()

	scripted, err := demo.New(ctx, rt, "scripted", demo.Scripted(), 4)
	if err != nil {
		log.Error("loading the program", "err", err)
		os.Exit(1)
	}
	var withJev *demo.Dispatcher
	if key != "" {
		if withJev, err = demo.New(ctx, rt, "jev", jev.New(jev.Options{APIKey: key, Model: *model}), 16); err != nil {
			log.Error("loading the program", "err", err)
			os.Exit(1)
		}
	}

	if *try {
		d := scripted
		if withJev != nil {
			d = withJev
		}
		if err := tryWishes(ctx, os.Stdout, d, flag.Args()); err != nil {
			log.Error("dispatching", "err", err)
			os.Exit(1)
		}
		return
	}

	api := demo.NewServer(demo.Config{Jev: withJev, Scripted: scripted, DailyCap: *dailyCap,
		PerMinute: *perMinute, IPHeader: *ipHeader, Logger: log})
	mux := http.NewServeMux()
	mux.Handle("/api/demo/", api.Handler())
	if *static != "" {
		mux.Handle("/", site(*static))
	}
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	log.Info("jeva-demo listening", "addr", *addr, "jev", withJev != nil)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("serving", "err", err)
		os.Exit(1)
	}
}

// loadEnv sets variables from KEY=value lines, without replacing variables
// already set. Blank lines and lines starting with # are skipped; values
// may be quoted.
func loadEnv(file string) error {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			return fmt.Errorf("%s:%d: expected KEY=value", file, n)
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

// site serves a built site as nginx does: /x is x.html or x/index.html.
func site(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + r.URL.Path)
		full := filepath.Join(dir, filepath.FromSlash(p))
		if fi, err := os.Stat(full); err == nil && !fi.IsDir() || strings.HasSuffix(r.URL.Path, "/") {
			files.ServeHTTP(w, r)
			return
		}
		if _, err := os.Stat(full + ".html"); err == nil {
			http.ServeFile(w, r, full+".html")
			return
		}
		w.WriteHeader(http.StatusNotFound)
		http.ServeFile(w, r, filepath.Join(dir, "404.html"))
	})
}

var samples = []string{
	"more money",
	"a promotion",
	"to see my friends more often",
	"to lose ten kilos",
	"a cheaper apartment",
	"to feel loved",
	"the neighbours to stop partying every night",
	"to learn the guitar",
	"free healthcare",
	"a baby",
	"to quit my job",
	"a long holiday by the sea",
}

func tryWishes(ctx context.Context, w io.Writer, d *demo.Dispatcher, wishes []string) error {
	if len(wishes) == 0 {
		wishes = samples
	}
	mood := demo.Neutral()
	for _, wish := range wishes {
		o, err := d.Dispatch(ctx, wish, mood)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "I want %s\n", wish)
		for _, a := range demo.Agents {
			mark := " "
			for _, s := range o.Sent {
				if s == a {
					mark = "→"
				}
			}
			fmt.Fprintf(w, "  %s %-10s %4.2f\n", mark, a, o.P[a])
		}
		var parts []string
		for _, f := range demo.Feelings {
			parts = append(parts, fmt.Sprintf("%s %.1f (%.0f%% sure)", f, o.Mood[f], 100*o.Sure[f]))
		}
		fmt.Fprintf(w, "  mood: %s\n\n", strings.Join(parts, ", "))
		mood = o.Mood
	}
	return nil
}

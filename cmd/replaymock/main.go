// replaymock is a CLI that records HTTP and PostgreSQL traffic into YAML
// fixtures and replays HTTP responses deterministically from them.
//
//	replaymock record  -listen :18080 -target http://localhost:8080 -dir fixtures
//	replaymock replay  -listen :18081 -dir fixtures
//	replaymock pgrecord -listen :15432 -target localhost:5432 -dir fixtures
//	replaymock ls      -dir fixtures
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"

	"github.com/ChethankumarGS/replaymock/internal/fixture"
	"github.com/ChethankumarGS/replaymock/internal/httpproxy"
	"github.com/ChethankumarGS/replaymock/internal/pgproxy"
)

func main() {
	log.SetPrefix("replaymock ")
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "record":
		err = cmdRecord(os.Args[2:])
	case "replay":
		err = cmdReplay(os.Args[2:])
	case "pgrecord":
		err = cmdPGRecord(os.Args[2:])
	case "ls":
		err = cmdLs(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `replaymock - HTTP & SQL traffic recorder for deterministic tests

usage:
  replaymock record   -listen :18080 -target http://localhost:8080 -dir fixtures
  replaymock replay   -listen :18081 -dir fixtures
  replaymock pgrecord -listen :15432 -target localhost:5432 -dir fixtures
  replaymock ls       -dir fixtures
`)
}

func cmdRecord(args []string) error {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	listen := fs.String("listen", ":18080", "address to listen on")
	target := fs.String("target", "", "live service to proxy to, e.g. http://localhost:8080 (required)")
	dir := fs.String("dir", "fixtures", "fixture directory")
	fs.Parse(args)
	if *target == "" {
		return fmt.Errorf("-target is required")
	}
	u, err := url.Parse(*target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("invalid -target %q: need scheme and host", *target)
	}
	store, err := fixture.Load(*dir)
	if err != nil {
		return err
	}
	h := httpproxy.NewRecordHandler(u, store, func(sig string, isNew bool) {
		verb := "recorded"
		if !isNew {
			verb = "repeat"
		}
		log.Printf("%s fixture %s", verb, sig[:16])
	})
	log.Printf("recording %s -> %s, fixtures in %s", *listen, *target, *dir)
	return http.ListenAndServe(*listen, h)
}

func cmdReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	listen := fs.String("listen", ":18081", "address to listen on")
	dir := fs.String("dir", "fixtures", "fixture directory")
	fs.Parse(args)
	store, err := fixture.Load(*dir)
	if err != nil {
		return err
	}
	h := httpproxy.NewReplayHandler(store, func(sig string, hit bool) {
		if hit {
			log.Printf("hit  %s", sig[:16])
		} else {
			log.Printf("MISS %s", sig[:16])
		}
	})
	log.Printf("replaying %d fixtures from %s on %s (no upstream contacted)", len(store.Fixtures), *dir, *listen)
	return http.ListenAndServe(*listen, h)
}

func cmdPGRecord(args []string) error {
	fs := flag.NewFlagSet("pgrecord", flag.ExitOnError)
	listen := fs.String("listen", ":15432", "address to listen on")
	target := fs.String("target", "localhost:5432", "PostgreSQL host:port")
	dir := fs.String("dir", "fixtures", "fixture directory")
	fs.Parse(args)
	store, err := fixture.Load(*dir)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	p := &pgproxy.Proxy{Target: *target, Store: store, OnSave: func(q fixture.PGQuery) {
		status := q.Tag
		if q.Error != "" {
			status = "ERROR: " + q.Error
		}
		log.Printf("captured query (%dms, %s): %.80s", q.DurationMs, status, q.Query)
	}}
	log.Printf("capturing PostgreSQL traffic %s -> %s into %s (sslmode=disable only)", *listen, *target, *dir)
	return p.ListenAndServe(ln)
}

func cmdLs(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	dir := fs.String("dir", "fixtures", "fixture directory")
	fs.Parse(args)
	store, err := fixture.Load(*dir)
	if err != nil {
		return err
	}
	fmt.Printf("%d HTTP fixtures, %d captured queries in %s\n\n", len(store.Fixtures), len(store.Queries), *dir)
	for _, f := range store.Fixtures {
		fmt.Printf("%s  %s %s -> %d  (%s, %dx seen)\n",
			f.Signature[:16], f.Request.Method, f.Request.Path, f.Response.Status, f.RecordedAt, f.RepeatCount+1)
	}
	for _, q := range store.Queries {
		status := q.Tag
		if q.Error != "" {
			status = "ERROR"
		}
		fmt.Printf("pg  %6dms  %-12s  %.72s\n", q.DurationMs, status, q.Query)
	}
	return nil
}

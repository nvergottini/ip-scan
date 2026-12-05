package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxConcurrentScans limits how many targets the server scans at once; each
// scan already pings up to -concurrency addresses in parallel.
const maxConcurrentScans = 4

// scanServer serves the web page. Results are cached per target for ttl. The
// preset file is re-read on every page load, so edits show up without a
// restart.
type scanServer struct {
	pinger Pinger
	opts   Options // OnResult and Show must be nil: views filter cached results
	file   string  // preset file; empty for none
	ttl    time.Duration
	logw   io.Writer
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]*cacheEntry // by targetKey
	sem   chan struct{}          // limits simultaneous scans
}

func newScanServer(p Pinger, opts Options, file string, ttl time.Duration, logw io.Writer) *scanServer {
	return &scanServer{
		pinger: p, opts: opts, file: file, ttl: ttl, logw: logw, now: time.Now,
		cache: map[string]*cacheEntry{},
		sem:   make(chan struct{}, maxConcurrentScans),
	}
}

type cacheEntry struct {
	mu   sync.Mutex // held while scanning, so requests for one target share a scan
	snap *snapshot
}

// snapshot is one complete scan of a target.
type snapshot struct {
	results []Result
	scanned time.Time
	took    time.Duration
}

// current returns scan results for addrs, from the cache if they are fresh.
// With force it scans again, unless another request finished a scan of the
// same target after this one arrived (two people pressing "Refresh" at once).
func (s *scanServer) current(ctx context.Context, target string, addrs []netip.Addr, force bool) *snapshot {
	arrived := s.now()
	key := targetKey(addrs)

	s.mu.Lock()
	s.evictLocked(arrived)
	e := s.cache[key]
	if e == nil {
		e = &cacheEntry{}
		s.cache[key] = e
	}
	s.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.snap; c != nil {
		if force && !c.scanned.Before(arrived) {
			return c
		}
		if !force && s.fresh(c, s.now()) {
			return c
		}
	}

	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	// Not tied to the request: if the browser gives up, the scan still
	// finishes and fills the cache for the next request.
	start := s.now()
	results := scan(context.WithoutCancel(ctx), s.pinger, addrs, s.opts)
	e.snap = &snapshot{results: results, scanned: start, took: s.now().Sub(start)}
	fmt.Fprintf(s.logw, "ip-scan: scanned %s (%d addresses, %d alive) in %s\n",
		target, len(results), countAlive(results), e.snap.took.Round(100*time.Millisecond))
	return e.snap
}

func (s *scanServer) fresh(c *snapshot, now time.Time) bool {
	return s.ttl > 0 && now.Sub(c.scanned) < s.ttl
}

// evictLocked drops cached targets whose results have expired, so that
// ad-hoc scans do not accumulate. Entries being scanned are left alone.
func (s *scanServer) evictLocked(now time.Time) {
	for key, e := range s.cache {
		if !e.mu.TryLock() {
			continue
		}
		if e.snap == nil || !s.fresh(e.snap, now) {
			delete(s.cache, key)
		}
		e.mu.Unlock()
	}
}

func countAlive(results []Result) int {
	n := 0
	for _, r := range results {
		if r.Alive {
			n++
		}
	}
	return n
}

func (s *scanServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handlePage)
	mux.HandleFunc("POST /refresh", s.handleRefresh)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	return mux
}

// Values of the "show" query parameter.
const (
	showAll   = ""
	showAlive = "alive"
	showDead  = "dead"
)

func parseShow(s string) string {
	switch s {
	case showAlive, showDead:
		return s
	}
	return showAll
}

// pageURL is the page address for a target and filter, relative so it also
// works behind a reverse proxy under a sub-path.
func pageURL(target, show string) string {
	q := url.Values{}
	if target != "" {
		q.Set("target", target)
	}
	if show != showAll {
		q.Set("show", show)
	}
	if e := q.Encode(); e != "" {
		return "./?" + e
	}
	return "./"
}

func (s *scanServer) handlePage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	target := strings.TrimSpace(q.Get("target"))
	show := parseShow(q.Get("show"))

	var page pageData
	var presets []preset
	if s.file != "" {
		var err error
		if presets, err = readPresets(s.file); err != nil {
			fmt.Fprintf(s.logw, "ip-scan: %v\n", err)
			page.FileError = "Cannot read the subnet list: " + err.Error()
		}
	}
	status := http.StatusOK

	var addrs []netip.Addr
	if target != "" {
		var err error
		if addrs, err = parseTargets(target); err != nil {
			page.Error = err.Error()
			page.Input = target
			status = http.StatusBadRequest
		}
	}

	// The field is left empty after a scan, since the browser filters the
	// suggestions by its contents; the results heading shows the target. A
	// target that matches a preset (however it was written) is shown under
	// the preset's name, with its comment.
	page.Presets = presets
	var selected *preset
	for i, p := range presets {
		if addrs != nil && p.key == targetKey(addrs) {
			selected = &presets[i]
			break
		}
	}

	if addrs != nil {
		snap := s.current(r.Context(), target, addrs, false)
		page.Report = s.report(target, selected, show, snap)
	}

	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, page); err != nil {
		fmt.Fprintf(s.logw, "ip-scan: rendering page: %v\n", err)
		http.Error(w, "cannot render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (s *scanServer) report(target string, p *preset, show string, snap *snapshot) *report {
	rep := &report{
		Target:   target,
		Show:     show,
		ShowFQDN: s.opts.Resolver != nil,
		Scanned:  snap.scanned.UTC().Format("2006-01-02 15:04:05 MST"),
		Took:     snap.took.Round(100 * time.Millisecond).String(),
		Total:    len(snap.results),
		Alive:    countAlive(snap.results),
	}
	if p != nil {
		rep.Target, rep.Comment = p.Target, p.Comment
	}
	rep.Dead = rep.Total - rep.Alive
	if s.ttl > 0 {
		rep.CachedUntil = snap.scanned.Add(s.ttl).UTC().Format("15:04 MST")
	}
	for _, f := range []struct {
		show, label string
		n           int
	}{{showAll, "All", rep.Total}, {showAlive, "Alive", rep.Alive}, {showDead, "Dead", rep.Dead}} {
		rep.Nav = append(rep.Nav, navLink{
			Label: f.label, Count: f.n, URL: pageURL(rep.Target, f.show), Active: f.show == show,
		})
	}
	for _, r := range snap.results {
		if show == showAll || r.Alive == (show == showAlive) {
			rep.Rows = append(rep.Rows, r)
		}
	}
	return rep
}

// handleRefresh scans the target again, ignoring the cache, then sends the
// browser back to its page.
func (s *scanServer) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := strings.TrimSpace(r.PostForm.Get("target"))
	show := parseShow(r.PostForm.Get("show"))
	addrs, err := parseTargets(target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.current(r.Context(), target, addrs, true)
	w.Header().Set("Location", pageURL(target, show))
	w.WriteHeader(http.StatusSeeOther)
}

// serve runs the web server on addr until ctx is cancelled (SIGINT or
// SIGTERM). Handling SIGTERM matters in a container, where the program is
// PID 1 and would otherwise ignore "podman stop" until it is killed.
func serve(ctx context.Context, addr string, s *scanServer) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	if s.file != "" {
		fmt.Fprintf(s.logw, "ip-scan: serving on %s with subnets from %s\n", addr, s.file)
	} else {
		fmt.Fprintf(s.logw, "ip-scan: serving on %s\n", addr)
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	fmt.Fprintln(s.logw, "ip-scan: shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

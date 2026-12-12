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

const (
	// maxConcurrentScans limits how many targets the server scans at once;
	// each scan already pings up to -concurrency addresses in parallel.
	maxConcurrentScans = 4
	// maxQueuedScans limits how many scans may wait for a free slot. Beyond
	// that, requests are turned away with 503 rather than piling up.
	maxQueuedScans = 16
)

// errBusy means the scan queue is full.
var errBusy = errors.New("the server is busy with other scans; try again in a minute")

// scanServer serves the web page. Results are cached per target for ttl. The
// preset file is re-read on every page load, so edits show up without a
// restart.
type scanServer struct {
	pinger Pinger
	opts   Options // OnResult and Show must be nil: views filter cached results
	file   string  // preset file; empty for none
	// basePath is the URL prefix the page is served under: "" for the root,
	// else e.g. "/ip-scan" (see cleanBasePath).
	basePath string
	ttl      time.Duration
	logw     io.Writer
	now      func() time.Time

	mu     sync.Mutex
	cache  map[string]*cacheEntry // by targetKey
	queued int                    // scans waiting for a slot in sem
	sem    chan struct{}          // limits simultaneous scans
}

func newScanServer(p Pinger, opts Options, file string, ttl time.Duration, logw io.Writer) *scanServer {
	return &scanServer{
		pinger: p, opts: opts, file: file, ttl: ttl, logw: logw, now: time.Now,
		cache: map[string]*cacheEntry{},
		sem:   make(chan struct{}, maxConcurrentScans),
	}
}

type cacheEntry struct {
	// lk is held while scanning, so requests for one target share a scan.
	// It is a channel rather than a mutex so that waiting can be abandoned.
	lk   chan struct{}
	snap *snapshot
}

func newCacheEntry() *cacheEntry { return &cacheEntry{lk: make(chan struct{}, 1)} }

// lock waits for the entry until ctx is done.
func (e *cacheEntry) lock(ctx context.Context) error {
	select {
	case e.lk <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *cacheEntry) tryLock() bool {
	select {
	case e.lk <- struct{}{}:
		return true
	default:
		return false
	}
}

func (e *cacheEntry) unlock() { <-e.lk }

// snapshot is one complete scan of a target.
type snapshot struct {
	results []Result
	scanned time.Time
	took    time.Duration
}

// current returns scan results for addrs, from the cache if they are fresh.
// With force it scans again, unless another request finished a scan of the
// same target after this one arrived (two people pressing "Refresh" at once).
//
// With noDNS the scan skips reverse DNS. Results with and without DNS are
// cached separately, so a refresh in one mode never shows the other's.
//
// It returns errBusy when a scan is needed but the queue is full, and ctx's
// error when the client goes away before the scan starts. Once started, a
// scan runs to the end regardless.
func (s *scanServer) current(ctx context.Context, target string, addrs []netip.Addr, noDNS, force bool) (*snapshot, error) {
	arrived := s.now()
	key := targetKey(addrs)
	opts := s.opts
	if noDNS {
		key += " nodns"
		opts.Resolver = nil
	}

	s.mu.Lock()
	s.evictLocked(arrived)
	e := s.cache[key]
	if e == nil {
		e = newCacheEntry()
		s.cache[key] = e
	}
	s.mu.Unlock()

	if err := e.lock(ctx); err != nil {
		return nil, err
	}
	defer e.unlock()
	if c := e.snap; c != nil {
		if force && !c.scanned.Before(arrived) {
			return c, nil
		}
		if !force && s.fresh(c, s.now()) {
			return c, nil
		}
	}

	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-s.sem }()
	// Not tied to the request: if the browser gives up, the scan still
	// finishes and fills the cache for the next request.
	start := s.now()
	results := scan(context.WithoutCancel(ctx), s.pinger, addrs, opts)
	e.snap = &snapshot{results: results, scanned: start, took: s.now().Sub(start)}
	var how string
	if noDNS {
		how = " without DNS"
	}
	fmt.Fprintf(s.logw, "ip-scan: scanned %s%s (%d addresses, %d alive) in %s\n",
		target, how, len(results), countAlive(results), e.snap.took.Round(100*time.Millisecond))
	return e.snap, nil
}

// acquire takes a scan slot, waiting in the queue if all are in use. It
// gives up with errBusy if the queue is full, or when ctx is done.
func (s *scanServer) acquire(ctx context.Context) error {
	select {
	case s.sem <- struct{}{}:
		return nil
	default:
	}
	s.mu.Lock()
	if s.queued >= maxQueuedScans {
		s.mu.Unlock()
		return errBusy
	}
	s.queued++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.queued--
		s.mu.Unlock()
	}()
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *scanServer) fresh(c *snapshot, now time.Time) bool {
	return s.ttl > 0 && now.Sub(c.scanned) < s.ttl
}

// evictLocked drops cached targets whose results have expired, so that
// ad-hoc scans do not accumulate. Entries being scanned are left alone.
func (s *scanServer) evictLocked(now time.Time) {
	for key, e := range s.cache {
		if !e.tryLock() {
			continue
		}
		if e.snap == nil || !s.fresh(e.snap, now) {
			delete(s.cache, key)
		}
		e.unlock()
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

// cleanBasePath validates -base-path and returns it without a trailing
// slash: "" for the root, else something like "/ip-scan" or "/tools/ip-scan".
func cleanBasePath(p string) (string, error) {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("-base-path must start with /, got %q", p)
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("-base-path %q has an empty, . or .. segment", p)
		}
		for _, r := range seg {
			ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)
			if !ok {
				return "", fmt.Errorf("-base-path %q may only contain letters, digits, - . _ ~ and /", p)
			}
		}
	}
	return p, nil
}

// routes serves the page under s.basePath. Page links and redirects are
// relative, so they need no change; only the routes and the redirect from
// the path without a trailing slash know the base path.
func (s *scanServer) routes() http.Handler {
	b := s.basePath
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+b+"/{$}", s.handlePage)
	mux.HandleFunc("POST "+b+"/refresh", s.handleRefresh)
	health := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") }
	mux.HandleFunc("GET "+b+"/healthz", health)
	if b != "" {
		// Container health checks that call the server directly keep working.
		mux.HandleFunc("GET /healthz", health)
		// "/ip-scan" must become "/ip-scan/", or the page's relative links
		// would resolve against "/".
		mux.HandleFunc("GET "+b, func(w http.ResponseWriter, r *http.Request) {
			target := b + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
		})
	}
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

// pageURL is the page address for a target, filter and DNS choice, relative
// so it also works behind a reverse proxy under a sub-path.
func pageURL(target, show string, noDNS bool) string {
	q := url.Values{}
	if target != "" {
		q.Set("target", target)
	}
	if show != showAll {
		q.Set("show", show)
	}
	if noDNS {
		q.Set("dns", "off")
	}
	if e := q.Encode(); e != "" {
		return "./?" + e
	}
	return "./"
}

func (s *scanServer) handlePage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	target, show := strings.TrimSpace(q.Get("target")), parseShow(q.Get("show"))
	page, status, ok := s.pageFor(r.Context(), target, show, s.noDNS(q.Get("dns")))
	if ok {
		s.writePage(w, page, status)
	}
}

// noDNS reports whether the "dns" form value asks to skip reverse DNS. The
// choice only exists when the server does DNS lookups at all (no -no-dns).
func (s *scanServer) noDNS(v string) bool {
	return s.opts.Resolver != nil && v == "off"
}

// pageFor builds the page for target, scanning it if the cache has no fresh
// results. It returns false if the client went away while waiting.
func (s *scanServer) pageFor(ctx context.Context, target, show string, noDNS bool) (pageData, int, bool) {
	page := pageData{DNSChoice: s.opts.Resolver != nil, NoDNS: noDNS}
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
		snap, err := s.current(ctx, target, addrs, noDNS, false)
		switch {
		case err == nil:
			page.Report = s.report(target, selected, show, noDNS, snap)
		case errors.Is(err, errBusy):
			page.Error = busyMessage
			page.Input = target
			status = http.StatusServiceUnavailable
		default:
			return page, 0, false
		}
	}
	return page, status, true
}

const busyMessage = "The server is busy with other scans. Try again in a minute."

func (s *scanServer) writePage(w http.ResponseWriter, page pageData, status int) {
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, page); err != nil {
		fmt.Fprintf(s.logw, "ip-scan: rendering page: %v\n", err)
		http.Error(w, "cannot render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "60")
	}
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (s *scanServer) report(target string, p *preset, show string, noDNS bool, snap *snapshot) *report {
	rep := &report{
		Target:   target,
		Show:     show,
		ShowFQDN: s.opts.Resolver != nil, // kept, empty, when this page skips DNS
		NoDNS:    noDNS,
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
			Label: f.label, Count: f.n, URL: pageURL(rep.Target, f.show, noDNS), Active: f.show == show,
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
// browser back to its page. If the server is too busy, it shows the page
// with the results it has and a message instead.
func (s *scanServer) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := strings.TrimSpace(r.PostForm.Get("target"))
	show := parseShow(r.PostForm.Get("show"))
	noDNS := s.noDNS(r.PostForm.Get("dns"))
	addrs, err := parseTargets(target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch _, err := s.current(r.Context(), target, addrs, noDNS, true); {
	case errors.Is(err, errBusy):
		page, status, ok := s.pageFor(r.Context(), target, show, noDNS)
		if !ok {
			return
		}
		if page.Error == "" {
			page.Error, status = busyMessage, http.StatusServiceUnavailable
		}
		s.writePage(w, page, status)
		return
	case err != nil:
		return // the client went away
	}
	w.Header().Set("Location", pageURL(target, show, noDNS))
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
		fmt.Fprintf(s.logw, "ip-scan: serving on %s at %s/ with subnets from %s\n", addr, s.basePath, s.file)
	} else {
		fmt.Fprintf(s.logw, "ip-scan: serving on %s at %s/\n", addr, s.basePath)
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

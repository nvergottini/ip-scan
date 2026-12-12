package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingPinger counts calls and treats the addresses in alive as reachable.
type countingPinger struct {
	alive map[string]bool
	calls atomic.Int32
}

func (c *countingPinger) Ping(_ context.Context, a netip.Addr, _ int, _ time.Duration) bool {
	c.calls.Add(1)
	return c.alive[a.String()]
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "subnets.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadPresets(t *testing.T) {
	path := writeFile(t, "# comment\r\n\r\n192.168.1.0/24, Office LAN\r\n  10.0.0.1-5  \n172.16.0.1,Lab, rack 2\n")
	got, err := readPresets(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []preset{
		{Target: "192.168.1.0/24", Comment: "Office LAN", key: "192.168.1.1-192.168.1.254"},
		{Target: "10.0.0.1-5", key: "10.0.0.1-10.0.0.5"},
		{Target: "172.16.0.1", Comment: "Lab, rack 2", key: "172.16.0.1-172.16.0.1"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d presets, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("preset %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestReadPresetsErrors(t *testing.T) {
	for content, want := range map[string]string{
		"10.0.0.0/24\n8.8.8.0/24, DNS\n": "subnets.txt:2: 8.8.8.1 is not a private address",
		"10.0.0.0/33\n":                  "subnets.txt:1: invalid subnet \"10.0.0.0/33\"",
		", no target\n":                  "subnets.txt:1: invalid IP address",
	} {
		if _, err := readPresets(writeFile(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", content, err, want)
		}
	}
	if _, err := readPresets(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Error("no error for a missing file")
	}
}

// testServer returns a server whose clock the test controls.
func testServer(t *testing.T, p Pinger, file string, dns bool) (*scanServer, *time.Time) {
	t.Helper()
	opts := Options{Count: 1, Timeout: time.Second, Concurrency: 8}
	if dns {
		opts.Resolver = fakeResolver{"192.168.1.1": "router.lan."}
	}
	s := newScanServer(p, opts, file, 15*time.Minute, io.Discard)
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func get(t *testing.T, h http.Handler, url string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	return rec.Code, rec.Body.String()
}

func TestPageNoTarget(t *testing.T) {
	file := writeFile(t, "192.168.1.0/24, Office LAN\n10.0.0.1\n")
	s, _ := testServer(t, &countingPinger{}, file, true)
	code, body := get(t, s.routes(), "/")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	for _, want := range []string{
		`<input id="target" name="target" value=""`,
		`<button type="button" class="toggle" tabindex="-1" aria-label="Show saved subnets" hidden>`,
		`<ul id="presets" role="listbox" aria-labelledby="target-label" hidden>`,
		`<li id="preset-0" role="option" data-value="192.168.1.0/24"><span>192.168.1.0/24</span><span class="comment">Office LAN</span></li>`,
		`<li id="preset-1" role="option" data-value="10.0.0.1"><span>10.0.0.1</span></li>`,
		`Choose a saved subnet, or enter`,
		`<script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "<table>") {
		t.Error("results table shown without a target")
	}
}

func TestPageWithoutFileHasNoSuggestions(t *testing.T) {
	s, _ := testServer(t, &countingPinger{}, "", true)
	_, body := get(t, s.routes(), "/")
	if strings.Contains(body, `id="presets"`) || strings.Contains(body, `class="toggle"`) || strings.Contains(body, "<script") {
		t.Error("suggestion list shown without -file")
	}
}

func TestPageReport(t *testing.T) {
	file := writeFile(t, "192.168.1.0/30, Uplink\n")
	p := &countingPinger{alive: map[string]bool{"192.168.1.1": true}}
	s, _ := testServer(t, p, file, true)
	// Written differently from the preset, but the same addresses.
	code, body := get(t, s.routes(), "/?target=192.168.1.1-2")
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	for _, want := range []string{
		`<h2>192.168.1.0/30 <span class="comment">— Uplink</span></h2>`,
		`<tr class="alive"><td class="dot"><span aria-hidden="true"></span></td><td>alive</td><td>192.168.1.1</td><td>router.lan</td></tr>`,
		`<tr class="dead"><td class="dot"><span aria-hidden="true"></span></td><td>dead</td><td>192.168.1.2</td><td></td></tr>`,
		`Scanned 2026-12-05 14:00:00 UTC in 0s · 2 addresses: 1 alive, 1 dead · cached until 14:15 UTC`,
		`<a href="./?show=alive&amp;target=192.168.1.0%2F30">Alive<span class="count">1</span></a>`,
		`<input type="hidden" name="target" value="192.168.1.0/30">`,
		`<th>FQDN</th>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// The field is left empty after a scan so that every suggestion shows.
	if !strings.Contains(body, `<input id="target" name="target" value=""`) {
		t.Error("target field filled after a scan")
	}
}

func TestPageAdHocTarget(t *testing.T) {
	s, _ := testServer(t, &countingPinger{}, "", false)
	_, body := get(t, s.routes(), "/?target=+10.0.0.1-3+")
	for _, want := range []string{
		`<input id="target" name="target" value=""`,
		`<h2>10.0.0.1-3</h2>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "FQDN") {
		t.Error("FQDN column shown with DNS disabled")
	}
}

func TestPageFilter(t *testing.T) {
	p := &countingPinger{alive: map[string]bool{"10.0.0.2": true}}
	s, _ := testServer(t, p, "", false)
	_, body := get(t, s.routes(), "/?target=10.0.0.1-3&show=dead")
	if n := strings.Count(body, `<tr class="dead">`); n != 2 || strings.Contains(body, `<tr class="alive">`) {
		t.Errorf("dead filter: %d dead rows, alive shown: %v", n, strings.Contains(body, `<tr class="alive">`))
	}
	if !strings.Contains(body, `class="active" aria-current="page">Dead`) {
		t.Error("Dead link not marked active")
	}
	if !strings.Contains(body, `<input type="hidden" name="show" value="dead">`) {
		t.Error("refresh form does not keep the filter")
	}
	_, body = get(t, s.routes(), "/?target=10.0.0.1&show=alive")
	if !strings.Contains(body, "No alive addresses") {
		t.Error("empty filtered view has no message")
	}
}

func TestPageInvalidTarget(t *testing.T) {
	p := &countingPinger{}
	s, _ := testServer(t, p, "", true)
	code, body := get(t, s.routes(), "/?target=8.8.8.8")
	if code != 400 {
		t.Errorf("status %d, want 400", code)
	}
	if !strings.Contains(body, "8.8.8.8 is not a private address") || !strings.Contains(body, `value="8.8.8.8"`) {
		t.Errorf("error or input missing: %s", body)
	}
	if p.calls.Load() != 0 {
		t.Error("pinged an invalid target")
	}
}

func TestPageBadPresetFile(t *testing.T) {
	file := writeFile(t, "8.8.8.0/24\n")
	s, _ := testServer(t, &countingPinger{}, file, false)
	code, body := get(t, s.routes(), "/?target=10.0.0.1")
	if code != 200 {
		t.Errorf("status %d", code)
	}
	if !strings.Contains(body, "Cannot read the subnet list") || !strings.Contains(body, "<h2>10.0.0.1</h2>") {
		t.Error("file error not shown, or ad-hoc scan blocked by it")
	}
}

func TestCache(t *testing.T) {
	p := &countingPinger{}
	s, now := testServer(t, p, "", false)
	h := s.routes()
	get(t, h, "/?target=10.0.0.0/30")
	get(t, h, "/?target=10.0.0.1-2") // same addresses, other notation
	get(t, h, "/?target=10.0.0.0/30&show=alive")
	if n := p.calls.Load(); n != 2 {
		t.Fatalf("%d pings after cached loads, want 2", n)
	}
	*now = now.Add(14 * time.Minute)
	get(t, h, "/?target=10.0.0.0/30")
	if n := p.calls.Load(); n != 2 {
		t.Fatalf("rescanned before the TTL: %d pings", n)
	}
	*now = now.Add(2 * time.Minute)
	get(t, h, "/?target=10.0.0.0/30")
	if n := p.calls.Load(); n != 4 {
		t.Fatalf("not rescanned after the TTL: %d pings", n)
	}
	get(t, h, "/?target=10.0.0.5")
	if n := p.calls.Load(); n != 5 {
		t.Fatalf("other target not scanned separately: %d pings", n)
	}
}

func TestCacheDisabled(t *testing.T) {
	p := &countingPinger{}
	s, _ := testServer(t, p, "", false)
	s.ttl = 0
	get(t, s.routes(), "/?target=10.0.0.1")
	get(t, s.routes(), "/?target=10.0.0.1")
	if n := p.calls.Load(); n != 2 {
		t.Errorf("%d pings with caching off, want 2", n)
	}
}

func TestCacheEviction(t *testing.T) {
	s, now := testServer(t, &countingPinger{}, "", false)
	get(t, s.routes(), "/?target=10.0.0.1")
	get(t, s.routes(), "/?target=10.0.0.2")
	*now = now.Add(20 * time.Minute)
	get(t, s.routes(), "/?target=10.0.0.3")
	if len(s.cache) != 1 {
		t.Errorf("%d cache entries after expiry, want 1", len(s.cache))
	}
}

func TestRefresh(t *testing.T) {
	p := &countingPinger{}
	s, now := testServer(t, p, "", false)
	h := s.routes()
	get(t, h, "/?target=10.0.0.1")
	*now = now.Add(time.Minute) // a refresh arrives after the cached scan
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/refresh", strings.NewReader("target=10.0.0.1&show=dead"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "./?show=dead&target=10.0.0.1" {
		t.Errorf("status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	if n := p.calls.Load(); n != 2 {
		t.Errorf("%d pings, want a forced rescan", n)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/refresh", strings.NewReader("target=8.8.8.8"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("invalid refresh target: status %d", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	s, _ := testServer(t, &countingPinger{}, "", false)
	if code, body := get(t, s.routes(), "/healthz"); code != 200 || body != "ok\n" {
		t.Errorf("healthz: %d %q", code, body)
	}
}

func TestRunServeUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"-serve", "10.0.0.1"},
		{"-serve", "-alive"},
		{"-file", "x.txt", "10.0.0.1"},
		{"-serve", "-cache-ttl", "-1m"},
	} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, &out, &errOut, &fakePinger{}); code != 2 {
			t.Errorf("%q: exit %d, want 2 (stderr %q)", args, code, errOut.String())
		}
	}
}

func TestRunServeBadFile(t *testing.T) {
	var out, errOut bytes.Buffer
	file := writeFile(t, "10.0.0.0/33\n")
	if code := run(context.Background(), []string{"-serve", "-file", file}, &out, &errOut, &fakePinger{}); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "subnets.txt:1:") {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestRunServeShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var errOut bytes.Buffer
	done := make(chan int)
	go func() {
		done <- run(ctx, []string{"-serve", "-listen", "127.0.0.1:0"}, io.Discard, &errOut, &fakePinger{})
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d, stderr %q", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
}

// blockingPinger holds every ping until release is closed, except for the
// addresses in free, which answer at once.
type blockingPinger struct {
	free    map[string]bool
	release chan struct{}
	mu      sync.Mutex
	pinged  []string
}

func (b *blockingPinger) Ping(_ context.Context, a netip.Addr, _ int, _ time.Duration) bool {
	b.mu.Lock()
	b.pinged = append(b.pinged, a.String())
	b.mu.Unlock()
	if !b.free[a.String()] {
		<-b.release
	}
	return true
}

func (b *blockingPinger) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pinged)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (s *scanServer) queuedScans() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queued
}

// fillScanSlots starts maxConcurrentScans scans that block, then queues
// queue more, and returns a channel that gets each request's status.
func fillScanSlots(t *testing.T, s *scanServer, p *blockingPinger, queue int) chan int {
	t.Helper()
	h := s.routes()
	before := p.count()
	codes := make(chan int, maxConcurrentScans+queue)
	for i := range maxConcurrentScans + queue {
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/?target=10.0.1.%d", i+1), nil))
			codes <- rec.Code
		}()
		if i == maxConcurrentScans-1 {
			waitFor(t, "scans to start", func() bool { return p.count() == before+maxConcurrentScans })
		}
	}
	waitFor(t, "scans to queue", func() bool { return s.queuedScans() == queue })
	return codes
}

func TestScanQueueFull(t *testing.T) {
	p := &blockingPinger{release: make(chan struct{})}
	s, _ := testServer(t, p, "", false)
	codes := fillScanSlots(t, s, p, maxQueuedScans)

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/?target=10.0.0.99", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("full queue: status %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if body := rec.Body.String(); !strings.Contains(body, "busy with other scans") || !strings.Contains(body, `value="10.0.0.99"`) {
		t.Errorf("full queue: page lacks the message or the target:\n%s", body)
	}

	close(p.release)
	for range maxConcurrentScans + maxQueuedScans {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("queued request: status %d", code)
		}
	}
	if n := p.count(); n != maxConcurrentScans+maxQueuedScans {
		t.Errorf("%d pings, want every queued scan to run", n)
	}
}

func TestAbandonedWaitDoesNotScan(t *testing.T) {
	p := &blockingPinger{release: make(chan struct{})}
	s, _ := testServer(t, p, "", false)
	codes := fillScanSlots(t, s, p, 0)
	h := s.routes()

	// One request waits for a scan slot, another for the scan of the same
	// target that is already running. Both clients give up.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *httptest.ResponseRecorder, 2)
	for _, target := range []string{"10.0.0.99", "10.0.1.1"} {
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", "/?target="+target, nil).WithContext(ctx))
			done <- rec
		}()
	}
	waitFor(t, "a scan to queue", func() bool { return s.queuedScans() == 1 })
	time.Sleep(10 * time.Millisecond) // let the second request reach the entry lock
	cancel()
	for range 2 {
		select {
		case rec := <-done:
			if rec.Body.Len() != 0 {
				t.Errorf("abandoned request wrote a page")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("abandoned request still waiting")
		}
	}
	if n := s.queuedScans(); n != 0 {
		t.Errorf("%d scans still queued", n)
	}

	close(p.release)
	for range maxConcurrentScans {
		<-codes
	}
	if slices.Contains(p.pinged, "10.0.0.99") {
		t.Error("abandoned scan ran anyway")
	}
}

func TestRefreshWhenBusy(t *testing.T) {
	p := &blockingPinger{release: make(chan struct{}), free: map[string]bool{"10.0.0.99": true}}
	s, now := testServer(t, p, "", false)
	get(t, s.routes(), "/?target=10.0.0.99")
	*now = now.Add(time.Minute)
	codes := fillScanSlots(t, s, p, maxQueuedScans)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/refresh", strings.NewReader("target=10.0.0.99"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.routes().ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(body, "busy with other scans") {
		t.Errorf("refresh when busy: status %d\n%s", rec.Code, body)
	}
	if !strings.Contains(body, "<h2>10.0.0.99") {
		t.Errorf("refresh when busy: cached results not shown\n%s", body)
	}

	close(p.release)
	for range maxConcurrentScans + maxQueuedScans {
		<-codes
	}
}

func TestCleanBasePath(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false},
		{"/", "", false},
		{"/ip-scan", "/ip-scan", false},
		{"/ip-scan/", "/ip-scan", false},
		{"/tools/ip-scan_v2.1~x", "/tools/ip-scan_v2.1~x", false},
		{"ip-scan", "", true},
		{"/a//b", "", true},
		{"/a/../b", "", true},
		{"/{x}", "", true},
		{"/with space", "", true},
	}
	for _, tt := range tests {
		got, err := cleanBasePath(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("cleanBasePath(%q) = %q, %v; want %q, error %v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestBasePath(t *testing.T) {
	s, now := testServer(t, &countingPinger{}, "", false)
	s.basePath = "/tools/ip-scan"
	ts := httptest.NewServer(s.routes())
	defer ts.Close()
	client := ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	tests := []struct {
		method, path, body string
		status             int
		location           string
	}{
		{"GET", "/tools/ip-scan/", "", 200, ""},
		{"GET", "/tools/ip-scan/?target=10.0.0.1&show=alive", "", 200, ""},
		{"GET", "/tools/ip-scan", "", 301, "/tools/ip-scan/"},
		{"GET", "/tools/ip-scan?target=10.0.0.1", "", 301, "/tools/ip-scan/?target=10.0.0.1"},
		{"GET", "/tools/ip-scan/healthz", "", 200, ""},
		{"GET", "/healthz", "", 200, ""},
		{"POST", "/tools/ip-scan/refresh", "target=10.0.0.1", 303, "./?target=10.0.0.1"},
		{"GET", "/", "", 404, ""},
		{"GET", "/?target=10.0.0.1", "", 404, ""},
		{"POST", "/refresh", "target=10.0.0.1", 404, ""},
		{"GET", "/tools/ip-scanx/", "", 404, ""},
	}
	for _, tt := range tests {
		*now = now.Add(time.Minute) // so each refresh rescans
		req, _ := http.NewRequest(tt.method, ts.URL+tt.path, strings.NewReader(tt.body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.status || resp.Header.Get("Location") != tt.location {
			t.Errorf("%s %s: status %d, Location %q; want %d, %q", tt.method, tt.path, resp.StatusCode, resp.Header.Get("Location"), tt.status, tt.location)
		}
	}

	// The page's own links stay relative, so they resolve under the base path.
	resp, err := client.Get(ts.URL + "/tools/ip-scan/?target=10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`action="./"`, `action="refresh"`, `href="./?show=alive&amp;target=10.0.0.1"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("page missing relative link %q", want)
		}
	}
	if strings.Contains(string(body), `href="/`) || strings.Contains(string(body), `action="/`) {
		t.Error("page contains an absolute link")
	}
}

func TestRunBasePathErrors(t *testing.T) {
	for want, args := range map[string][]string{
		"must start with /":       {"-serve", "-base-path", "ip-scan"},
		"may only contain":        {"-serve", "-base-path", "/ip scan"},
		"-base-path needs -serve": {"-base-path", "/ip-scan", "10.0.0.1"},
	} {
		var errOut bytes.Buffer
		if code := run(context.Background(), args, io.Discard, &errOut, &fakePinger{}); code != 2 || !strings.Contains(errOut.String(), want) {
			t.Errorf("%q: exit %d, stderr %q; want 2 and %q", args, code, errOut.String(), want)
		}
	}
}

func TestTargetKey(t *testing.T) {
	key := func(target string) string {
		t.Helper()
		addrs, err := parseTargets(target)
		if err != nil {
			t.Fatal(err)
		}
		return targetKey(addrs)
	}
	if a, b := key("10.0.0.0/30"), key("10.0.0.1-2"); a != b || a != "10.0.0.1-10.0.0.2" {
		t.Errorf("same addresses, different keys: %q, %q", a, b)
	}
	// A target with gaps lists its addresses, so it cannot share a key with
	// the range between its ends.
	if k := key("10.0.1-2.5"); k != "10.0.1.5,10.0.2.5" {
		t.Errorf("10.0.1-2.5: key %q", k)
	}
	if k := key("10.0.1-2.255"); k != "10.0.1.255,10.0.2.255" {
		t.Errorf("10.0.1-2.255: key %q", k)
	}
}

func TestPageThirdOctetTarget(t *testing.T) {
	p := &countingPinger{alive: map[string]bool{"10.0.2.1": true}}
	s, _ := testServer(t, p, writeFile(t, "10.0.1-3.1, Site gateways\n"), false)
	code, body := get(t, s.routes(), "/?target=10.0.1-3.1")
	if code != 200 || p.calls.Load() != 3 {
		t.Fatalf("status %d, %d pings", code, p.calls.Load())
	}
	for _, want := range []string{"Site gateways", "<td>10.0.1.1</td>", "<td>10.0.2.1</td>", "<td>10.0.3.1</td>", "1 alive, 2 dead"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestPageSkipDNS(t *testing.T) {
	p := &countingPinger{alive: map[string]bool{"10.0.0.1": true}}
	s, now := testServer(t, p, "", false)
	res := &countingResolver{}
	s.opts.Resolver = res
	h := s.routes()

	_, body := get(t, h, "/?target=10.0.0.1")
	if !strings.Contains(body, "host.example") || len(res.lookup) != 1 {
		t.Fatalf("with DNS: %d lookups, page lacks the name", len(res.lookup))
	}
	if !strings.Contains(body, `<input type="checkbox" name="dns" value="off">`) {
		t.Error("checkbox missing or ticked")
	}

	// The same target without DNS is scanned again, keeps the FQDN column
	// empty, and carries the choice in its links and refresh form.
	code, body := get(t, h, "/?target=10.0.0.1&show=alive&dns=off")
	if code != 200 || p.calls.Load() != 2 || len(res.lookup) != 1 {
		t.Fatalf("without DNS: status %d, %d pings, %d lookups", code, p.calls.Load(), len(res.lookup))
	}
	for _, want := range []string{
		`value="off" checked>`, "<th>FQDN</th>", "<td>10.0.0.1</td><td></td>", "DNS lookups skipped",
		`href="./?dns=off&amp;target=10.0.0.1"`, `href="./?dns=off&amp;show=dead&amp;target=10.0.0.1"`,
		`<input type="hidden" name="dns" value="off">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("without DNS: page lacks %q", want)
		}
	}
	if strings.Contains(body, "host.example") {
		t.Error("without DNS: cached name shown")
	}

	// Both results stay cached.
	get(t, h, "/?target=10.0.0.1")
	get(t, h, "/?target=10.0.0.1&dns=off")
	if p.calls.Load() != 2 {
		t.Errorf("%d pings, want both modes cached", p.calls.Load())
	}

	// A refresh without DNS rescans only that mode and returns to it.
	*now = now.Add(time.Minute)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/refresh", strings.NewReader("target=10.0.0.1&dns=off"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "./?dns=off&target=10.0.0.1" {
		t.Errorf("refresh: status %d, Location %q", rec.Code, loc)
	}
	if p.calls.Load() != 3 || len(res.lookup) != 1 {
		t.Errorf("refresh: %d pings, %d lookups", p.calls.Load(), len(res.lookup))
	}
}

func TestPageNoDNSServer(t *testing.T) {
	s, _ := testServer(t, &countingPinger{}, "", false) // as with -no-dns
	_, body := get(t, s.routes(), "/?target=10.0.0.1&dns=off")
	for _, unwanted := range []string{`type="checkbox"`, "<th>FQDN</th>", "DNS lookups skipped", "dns=off"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("-no-dns server page has %q", unwanted)
		}
	}
}

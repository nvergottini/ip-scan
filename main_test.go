package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseTargets(t *testing.T) {
	tests := []struct {
		in          string
		n           int
		first, last string
		wantErr     string
	}{
		{in: "10.0.0.5", n: 1, first: "10.0.0.5", last: "10.0.0.5"},
		{in: "192.168.1.0/24", n: 254, first: "192.168.1.1", last: "192.168.1.254"},
		{in: "192.168.1.77/24", n: 254, first: "192.168.1.1", last: "192.168.1.254"},
		{in: "10.0.0.8/29", n: 6, first: "10.0.0.9", last: "10.0.0.14"},
		{in: "10.0.0.4/30", n: 2, first: "10.0.0.5", last: "10.0.0.6"},
		{in: "10.0.0.4/31", n: 2, first: "10.0.0.4", last: "10.0.0.5"},
		{in: "10.0.0.4/32", n: 1, first: "10.0.0.4", last: "10.0.0.4"},
		{in: "10.0.0.10-10.0.0.20", n: 11, first: "10.0.0.10", last: "10.0.0.20"},
		{in: "10.0.0.10-20", n: 11, first: "10.0.0.10", last: "10.0.0.20"},
		{in: "10.0.0.0-10.0.0.255", n: 256, first: "10.0.0.0", last: "10.0.0.255"},
		{in: "10.0.0.200-10.0.1.199", n: 256, first: "10.0.0.200", last: "10.0.1.199"},
		{in: "10.0.0.255-10.0.1.0", n: 2, first: "10.0.0.255", last: "10.0.1.0"},
		// A larger network: the /24 holding the address, skipping only the
		// network's own network and broadcast addresses.
		{in: "192.168.0.0/23", n: 255, first: "192.168.0.1", last: "192.168.0.255"},
		{in: "192.168.1.0/23", n: 255, first: "192.168.1.0", last: "192.168.1.254"},
		{in: "192.168.1.77/23", n: 255, first: "192.168.1.0", last: "192.168.1.254"},
		{in: "10.0.5.1/22", n: 256, first: "10.0.5.0", last: "10.0.5.255"},
		{in: "10.0.0.9/8", n: 255, first: "10.0.0.1", last: "10.0.0.255"},
		{in: "10.255.255.1/8", n: 255, first: "10.255.255.0", last: "10.255.255.254"},
		{in: "172.20.3.4/12", n: 256, first: "172.20.3.0", last: "172.20.3.255"},
		{in: "10.0.0.0/7", wantErr: "network 10.0.0.0/7 is not private"},
		{in: "172.16.0.0/11", wantErr: "is not private"},
		{in: "8.8.8.0/16", wantErr: "is not private"},
		{in: "10.0.0.0/33", wantErr: "invalid subnet"},
		// One last octet across the third octet.
		{in: "10.10.*.10", n: 256, first: "10.10.0.10", last: "10.10.255.10"},
		{in: "10.10.1-100.10", n: 100, first: "10.10.1.10", last: "10.10.100.10"},
		{in: "10.10.5-5.0", n: 1, first: "10.10.5.0", last: "10.10.5.0"},
		{in: "192.168.*.255", n: 256, first: "192.168.0.255", last: "192.168.255.255"},
		{in: "172.16.0-255.1", n: 256, first: "172.16.0.1", last: "172.16.255.1"},
		{in: "10.10.100-1.10", wantErr: "end is before start"},
		{in: "10.10.1-256.10", wantErr: "invalid third-octet range"},
		{in: "10.10.1-.10", wantErr: "invalid third-octet range"},
		{in: "10.10.a-b.10", wantErr: "invalid third-octet range"},
		{in: "10.10.*.256", wantErr: "invalid target"},
		{in: "10.10.*.1-5", wantErr: "invalid target"},
		{in: "10.*.*.1", wantErr: "invalid target"},
		{in: "8.8.*.8", wantErr: "8.8.0.8 is not a private address"},
		{in: "172.31.*.1", n: 256, first: "172.31.0.1", last: "172.31.255.1"},
		{in: "10.0.0.0-10.0.1.0", wantErr: "maximum is 256"},
		{in: "10.0.0.20-10", wantErr: "end is before start"},
		{in: "10.0.0.1-256", wantErr: "invalid range end"},
		{in: "10.0.0.256", wantErr: "invalid IP address"},
		{in: "::1", wantErr: "only IPv4"},
		{in: "fe80::/120", wantErr: "only IPv4"},
		{in: "host.example", wantErr: "invalid IP address"},
		// Only RFC 1918 addresses, at the edges of each block.
		{in: "172.16.0.0/24", n: 254, first: "172.16.0.1", last: "172.16.0.254"},
		{in: "172.31.255.0/24", n: 254, first: "172.31.255.1", last: "172.31.255.254"},
		{in: "10.255.255.255", n: 1, first: "10.255.255.255", last: "10.255.255.255"},
		{in: "192.168.255.200-255", n: 56, first: "192.168.255.200", last: "192.168.255.255"},
		{in: "8.8.8.8", wantErr: "8.8.8.8 is not a private address"},
		{in: "127.0.0.1", wantErr: "not a private address"},
		{in: "169.254.1.0/24", wantErr: "not a private address"},
		{in: "100.64.0.0/24", wantErr: "not a private address"},
		{in: "172.15.255.0/24", wantErr: "172.15.255.1 is not a private address"},
		{in: "172.32.0.0/24", wantErr: "not a private address"},
		{in: "11.0.0.1", wantErr: "not a private address"},
		{in: "192.169.0.1-10", wantErr: "not a private address"},
		// Ranges that start inside a block and run past its end.
		{in: "10.255.255.200-11.0.0.10", wantErr: "11.0.0.0 is not a private address"},
		{in: "172.31.255.250-172.32.0.5", wantErr: "172.32.0.0 is not a private address"},
		{in: "192.167.255.250-192.168.0.5", wantErr: "192.167.255.250 is not a private address"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := parseTargets(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.n || got[0].String() != tt.first || got[len(got)-1].String() != tt.last {
				t.Errorf("got %d addresses %v..%v, want %d %s..%s",
					len(got), got[0], got[len(got)-1], tt.n, tt.first, tt.last)
			}
		})
	}
}

// fakePinger treats the addresses in alive as reachable and records the
// options it was called with and the peak number of concurrent calls.
type fakePinger struct {
	alive   map[string]bool
	delay   time.Duration
	mu      sync.Mutex
	count   int
	timeout time.Duration
	active  atomic.Int32
	peak    atomic.Int32
}

func (f *fakePinger) Ping(ctx context.Context, a netip.Addr, count int, timeout time.Duration) bool {
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	f.mu.Lock()
	f.count, f.timeout = count, timeout
	f.mu.Unlock()
	time.Sleep(f.delay)
	return f.alive[a.String()]
}

type fakeResolver map[string]string

func (r fakeResolver) LookupAddr(_ context.Context, addr string) ([]string, error) {
	if name, ok := r[addr]; ok {
		return []string{name}, nil
	}
	return nil, errors.New("no PTR record")
}

func TestScan(t *testing.T) {
	addrs, _ := parseTargets("10.0.0.1-40")
	p := &fakePinger{alive: map[string]bool{"10.0.0.3": true, "10.0.0.39": true}, delay: 5 * time.Millisecond}
	res := fakeResolver{"10.0.0.3": "gw.example.com.", "10.0.0.4": "stale.example.com."}
	results := scan(context.Background(), p, addrs, Options{Count: 3, Timeout: time.Second, Concurrency: 7, Resolver: res})

	if len(results) != len(addrs) {
		t.Fatalf("got %d results, want %d", len(results), len(addrs))
	}
	for i, r := range results {
		if r.Addr != addrs[i] {
			t.Fatalf("result %d is %v, want %v (input order)", i, r.Addr, addrs[i])
		}
		wantAlive := r.Addr.String() == "10.0.0.3" || r.Addr.String() == "10.0.0.39"
		if r.Alive != wantAlive {
			t.Errorf("%v alive = %v, want %v", r.Addr, r.Alive, wantAlive)
		}
	}
	if results[2].FQDN != "gw.example.com" {
		t.Errorf("FQDN = %q, want trailing dot removed", results[2].FQDN)
	}
	if results[3].FQDN != "stale.example.com" {
		t.Errorf("dead address FQDN = %q, want it looked up too", results[3].FQDN)
	}
	if peak := p.peak.Load(); peak > 7 {
		t.Errorf("peak concurrency %d exceeds 7", peak)
	}
	if p.count != 3 || p.timeout != time.Second {
		t.Errorf("pinger got count %d timeout %v, want 3 and 1s", p.count, p.timeout)
	}
}

func TestScanNoDNS(t *testing.T) {
	addrs, _ := parseTargets("10.0.0.1")
	results := scan(context.Background(), &fakePinger{}, addrs, Options{Count: 1, Timeout: time.Second, Concurrency: 1})
	if results[0].FQDN != "" {
		t.Errorf("FQDN = %q with DNS disabled", results[0].FQDN)
	}
}

func TestRun(t *testing.T) {
	p := &fakePinger{alive: map[string]bool{"192.168.5.2": true}}
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"192.168.5.1-3", "-no-dns", "-count", "4", "-timeout", "1.5"}, &out, &errOut, p)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut.String())
	}
	want := "STATUS  IP ADDRESS\n" +
		"dead    192.168.5.1\n" +
		"alive   192.168.5.2\n" +
		"dead    192.168.5.3\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	if !strings.Contains(errOut.String(), "3 addresses scanned") || !strings.Contains(errOut.String(), "1 alive, 2 dead") {
		t.Errorf("summary missing: %q", errOut.String())
	}
	if p.count != 4 || p.timeout != 1500*time.Millisecond {
		t.Errorf("pinger got count %d timeout %v, want 4 and 1.5s", p.count, p.timeout)
	}
}

func TestRunDefaults(t *testing.T) {
	p := &fakePinger{delay: 20 * time.Millisecond}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"-no-dns", "10.1.1.0/24"}, &out, &errOut, p); code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut.String())
	}
	if p.count != 2 || p.timeout != time.Second {
		t.Errorf("defaults: count %d timeout %v, want 2 and 1s", p.count, p.timeout)
	}
	if peak := p.peak.Load(); peak != 64 {
		t.Errorf("default concurrency: peak %d, want 64", peak)
	}
}

func TestRunUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"10.0.0.1", "10.0.0.2"},
		{"10.0.0.0/33"},
		{"-count", "0", "10.0.0.1"},
		{"-timeout", "0", "10.0.0.1"},
		{"-timeout", "soon", "10.0.0.1"},
		{"-concurrency", "0", "10.0.0.1"},
		{"-bogus", "10.0.0.1"},
	} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, &out, &errOut, &fakePinger{}); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
		if out.Len() != 0 {
			t.Errorf("%q: unexpected stdout %q", args, out.String())
		}
	}
}

func TestTimeoutFlag(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"2": 2 * time.Second, "0.5": 500 * time.Millisecond, "750ms": 750 * time.Millisecond, "1m": time.Minute,
	} {
		var d secondsOrDuration
		if err := d.Set(in); err != nil || time.Duration(d) != want {
			t.Errorf("Set(%q) = %v, %v; want %v", in, time.Duration(d), err, want)
		}
	}
}

// TestICMPLoopback pings 127.0.0.1 for real. It is skipped where this process
// may not open an ICMP socket.
func TestICMPLoopback(t *testing.T) {
	p, err := newICMPPinger()
	if err != nil {
		t.Skip(err)
	}
	if !p.Ping(context.Background(), netip.MustParseAddr("127.0.0.1"), 1, time.Second) {
		t.Errorf("127.0.0.1 did not answer using %s", p.network)
	}
}

// fakeTerminal makes the given writers count as terminals of the given width
// for the rest of the test; every other writer is not a terminal.
func fakeTerminal(t *testing.T, width int, terms ...io.Writer) {
	origTerm, origWidth := isTerminal, terminalWidth
	isTerminal = func(w io.Writer) bool {
		for _, tw := range terms {
			if w == tw {
				return true
			}
		}
		return false
	}
	terminalWidth = func(io.Writer) int { return width }
	t.Cleanup(func() { isTerminal, terminalWidth = origTerm, origWidth })
}

func TestRunProgressOnTerminal(t *testing.T) {
	tests := []struct {
		name                   string
		stdoutTerm, stderrTerm bool
		wantBar                bool
	}{
		{"both terminals", true, true, true},
		{"stdout redirected", false, true, true},
		{"stderr redirected", true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			var terms []io.Writer
			if tt.stdoutTerm {
				terms = append(terms, &out)
			}
			if tt.stderrTerm {
				terms = append(terms, &errOut)
			}
			fakeTerminal(t, 80, terms...)
			p := &fakePinger{alive: map[string]bool{"10.0.0.2": true}}
			if code := run(context.Background(), []string{"-no-dns", "10.0.0.1-4"}, &out, &errOut, p); code != 0 {
				t.Fatalf("exit %d, stderr: %s", code, errOut.String())
			}
			e := errOut.String()
			if strings.ContainsAny(out.String(), "\r#·") {
				t.Errorf("progress leaked into stdout: %q", out.String())
			}
			if !tt.wantBar {
				if strings.ContainsAny(e, "\r#·") {
					t.Errorf("progress drawn: %q", e)
				}
				return
			}
			for _, want := range []string{"0/4  alive 0", "4/4  alive 1", "[" + strings.Repeat("#", 50) + "]"} {
				if !strings.Contains(e, want) {
					t.Errorf("stderr missing %q: %q", want, e)
				}
			}
			// The bar is erased before the summary.
			if !strings.Contains(e, "\r\033[K\n4 addresses scanned") {
				t.Errorf("bar not cleared before summary: %q", e)
			}
		})
	}
}

func TestRunNoProgressWhenNotTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"-no-dns", "10.0.0.1-4"}, &out, &errOut, &fakePinger{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.ContainsAny(errOut.String(), "\r#·") {
		t.Errorf("progress drawn without a terminal: %q", errOut.String())
	}
}

func TestProgressNarrowTerminal(t *testing.T) {
	fakeTerminal(t, 20)
	var buf bytes.Buffer
	pr := newProgress(&buf, 254)
	pr.add(Result{Alive: true})
	if strings.ContainsAny(buf.String(), "#·") || !strings.Contains(buf.String(), "1/254  alive 1") {
		t.Errorf("narrow terminal output: %q", buf.String())
	}
	for _, line := range strings.Split(buf.String(), "\r") {
		if n := len([]rune(strings.TrimSuffix(line, "\033[K"))); n >= 20 {
			t.Errorf("line %q is %d columns, wider than the terminal", line, n)
		}
	}
}

func TestWriteTableFQDN(t *testing.T) {
	results := []Result{
		{Addr: netip.MustParseAddr("10.0.0.1"), Alive: true, FQDN: "gw.example.com"},
		{Addr: netip.MustParseAddr("10.0.0.2")},
	}
	var buf bytes.Buffer
	writeTable(&buf, results, true, false)
	want := "STATUS  IP ADDRESS  FQDN\n" +
		"alive   10.0.0.1    gw.example.com\n" +
		"dead    10.0.0.2    \n"
	if buf.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestWriteTableColor(t *testing.T) {
	results := []Result{
		{Addr: netip.MustParseAddr("10.0.0.1"), Alive: true, FQDN: "gw.example.com"},
		{Addr: netip.MustParseAddr("10.0.0.20")},
	}
	var buf bytes.Buffer
	writeTable(&buf, results, true, true)
	want := "  \033[1mSTATUS\033[0m  \033[1mIP ADDRESS\033[0m  \033[1mFQDN\033[0m\n" +
		"\033[32m●\033[0m alive   10.0.0.1    gw.example.com\n" +
		"\033[31m●\033[0m \033[38;5;245mdead\033[0m    \033[38;5;245m10.0.0.20\033[0m   \n"
	if buf.String() != want {
		t.Errorf("output:\n%q\nwant:\n%q", buf.String(), want)
	}
}

func TestUseColor(t *testing.T) {
	var w bytes.Buffer
	fakeTerminal(t, 80, &w)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	if !useColor(&w) {
		t.Error("no color on a terminal")
	}
	if useColor(&bytes.Buffer{}) {
		t.Error("color on a non-terminal")
	}
	t.Setenv("NO_COLOR", "1")
	if useColor(&w) {
		t.Error("color with NO_COLOR set")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if useColor(&w) {
		t.Error("color with TERM=dumb")
	}
}

func TestWriteSummaryColor(t *testing.T) {
	results := []Result{{Alive: true}, {}, {}}
	var buf bytes.Buffer
	writeSummary(&buf, results, 1234*time.Millisecond, true)
	want := "\n3 addresses scanned in 1.2s: \033[32m1 alive\033[0m, \033[31m2 dead\033[0m\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestRunFilter(t *testing.T) {
	alive := map[string]bool{"10.0.0.2": true, "10.0.0.4": true}
	for flag, want := range map[string]string{
		"-alive": "STATUS  IP ADDRESS\nalive   10.0.0.2\nalive   10.0.0.4\n",
		"-dead":  "STATUS  IP ADDRESS\ndead    10.0.0.1\ndead    10.0.0.3\n",
	} {
		t.Run(flag, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(context.Background(), []string{"-no-dns", flag, "10.0.0.1-4"}, &out, &errOut, &fakePinger{alive: alive})
			if code != 0 {
				t.Fatalf("exit %d, stderr: %s", code, errOut.String())
			}
			if out.String() != want {
				t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
			}
			// The summary still covers every address scanned.
			if !strings.Contains(errOut.String(), "4 addresses scanned") || !strings.Contains(errOut.String(), "2 alive, 2 dead") {
				t.Errorf("summary: %q", errOut.String())
			}
		})
	}
}

func TestRunFilterBoth(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"-alive", "-dead", "10.0.0.1"}, &out, &errOut, &fakePinger{}); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "cannot be used together") {
		t.Errorf("stderr: %q", errOut.String())
	}
}

// countingResolver records which addresses were looked up.
type countingResolver struct {
	mu     sync.Mutex
	lookup []string
}

func (c *countingResolver) LookupAddr(_ context.Context, addr string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lookup = append(c.lookup, addr)
	return []string{"host.example."}, nil
}

func TestScanSkipsDNSForHiddenRows(t *testing.T) {
	addrs, _ := parseTargets("10.0.0.1-4")
	res := &countingResolver{}
	p := &fakePinger{alive: map[string]bool{"10.0.0.3": true}}
	results := scan(context.Background(), p, addrs, Options{
		Count: 1, Timeout: time.Second, Concurrency: 4, Resolver: res,
		Show: func(alive bool) bool { return alive },
	})
	if len(res.lookup) != 1 || res.lookup[0] != "10.0.0.3" {
		t.Errorf("looked up %v, want only 10.0.0.3", res.lookup)
	}
	if results[2].FQDN != "host.example" {
		t.Errorf("FQDN = %q", results[2].FQDN)
	}
}

func TestPermissionHint(t *testing.T) {
	for goos, want := range map[string]string{
		"windows": "Administrator",
		"linux":   "ping_group_range",
		"freebsd": "run as root",
	} {
		if got := permissionHint(goos); !strings.Contains(got, want) {
			t.Errorf("permissionHint(%q) = %q, want it to mention %q", goos, got, want)
		}
	}
}

func TestRunVersion(t *testing.T) {
	old := version
	defer func() { version = old }()
	version = "v1.2.3"
	var out, errOut bytes.Buffer
	// -version needs no target and is not a usage error.
	if code := run(context.Background(), []string{"-version"}, &out, &errOut, &fakePinger{}); code != 0 || out.String() != "ip-scan v1.2.3\n" {
		t.Errorf("exit %d, output %q, stderr %q", code, out.String(), errOut.String())
	}
}

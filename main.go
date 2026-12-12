// Command ip-scan ping-scans an IPv4 subnet or address range (at most a /24)
// and reports which addresses are alive or dead, with their reverse DNS names.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

const usageText = `Usage: ip-scan [options] TARGET
       ip-scan -serve [-file FILE] [options]

Ping-scans TARGET and lists each address as alive or dead, with its name
from reverse DNS. TARGET may cover at most 256 addresses (a /24), all
private (RFC 1918: 10.0.0.0/8, 172.16.0.0/12 or 192.168.0.0/16):

  192.168.1.10                single address
  192.168.1.0/24              subnet (/24 to /32; network and broadcast
                              addresses are skipped for /30 and larger)
  192.168.1.0/22              the /24 holding the address, in a larger
                              network: .0 and .255 are scanned unless they
                              are that network's network or broadcast
  192.168.1.10-192.168.1.50   range
  192.168.1.10-50             range by last octet
  10.10.*.1                   last octet 1 in every third octet (10.10.0.1,
                              10.10.1.1, ... 10.10.255.1)
  10.10.1-100.1               last octet 1 in third octets 1 to 100

With -serve, ip-scan runs a web server instead: a page with a field for
scanning any TARGET that, with -file, also suggests saved targets. Each
line of FILE is a TARGET, optionally followed by a comma and a comment
shown next to it; blank lines and lines starting with # are skipped.

Options:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, nil))
}

// run parses args, scans, and writes the report. It returns the exit code:
// 0 on success, 1 if the scan could not run or was interrupted, 2 on usage
// errors. A nil pinger means the real ICMP pinger.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, p Pinger) int {
	fs := flag.NewFlagSet("ip-scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usageText)
		fs.PrintDefaults()
	}
	count := fs.Int("count", 2, "ping attempts per address")
	timeout := secondsOrDuration(time.Second)
	fs.Var(&timeout, "timeout", "wait for each ping reply, in seconds or as a duration such as 500ms")
	concurrency := fs.Int("concurrency", 64, "addresses to ping at once")
	noDNS := fs.Bool("no-dns", false, "skip reverse DNS lookups")
	onlyAlive := fs.Bool("alive", false, "show only alive addresses")
	onlyDead := fs.Bool("dead", false, "show only dead addresses")
	showVersion := fs.Bool("version", false, "print the version and exit")
	serveMode := fs.Bool("serve", false, "run a web server instead of scanning TARGET")
	listen := fs.String("listen", ":8080", "`address` for -serve to listen on")
	basePath := fs.String("base-path", "/", "URL `path` for -serve to serve the page under, e.g. /ip-scan (for a reverse proxy that does not strip the prefix)")
	file := fs.String("file", "", "`file` of saved targets suggested on the -serve page, one per line with an optional \", comment\"")
	cacheTTL := fs.Duration("cache-ttl", 15*time.Minute, "how long -serve reuses a target's results; 0 scans on every page load")

	pos, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "ip-scan", versionString())
		return 0
	}
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "ip-scan: "+format+"\n", a...)
		return 2
	}
	switch {
	case *serveMode && len(pos) > 0:
		return usageErr("-serve takes no TARGET; enter targets on the web page")
	case *serveMode && (*onlyAlive || *onlyDead):
		return usageErr("-alive and -dead do not apply to -serve; the web page has its own filter")
	case !*serveMode && *file != "":
		return usageErr("-file needs -serve")
	case !*serveMode && *basePath != "/":
		return usageErr("-base-path needs -serve")
	case !*serveMode && len(pos) != 1:
		fs.Usage()
		return 2
	case *cacheTTL < 0:
		return usageErr("-cache-ttl cannot be negative")
	case *count < 1:
		return usageErr("-count must be at least 1")
	case timeout <= 0:
		return usageErr("-timeout must be greater than zero")
	case *concurrency < 1:
		return usageErr("-concurrency must be at least 1")
	case *onlyAlive && *onlyDead:
		return usageErr("-alive and -dead cannot be used together")
	}
	base, err := cleanBasePath(*basePath)
	if err != nil {
		return usageErr("%v", err)
	}
	var addrs []netip.Addr
	if *serveMode {
		// Check the preset file now so that mistakes show up at startup.
		// The page re-reads it on every load.
		if *file != "" {
			if _, err := readPresets(*file); err != nil {
				fmt.Fprintf(stderr, "ip-scan: %v\n", err)
				return 1
			}
		}
	} else if addrs, err = parseTargets(pos[0]); err != nil {
		return usageErr("%v", err)
	}

	if p == nil {
		ip, err := newICMPPinger()
		if err != nil {
			fmt.Fprintf(stderr, "ip-scan: %v\n", err)
			return 1
		}
		p = ip
	}
	opts := Options{Count: *count, Timeout: time.Duration(timeout), Concurrency: *concurrency}
	if !*noDNS {
		opts.Resolver = net.DefaultResolver
	}
	if *serveMode {
		s := newScanServer(p, opts, *file, *cacheTTL, stderr)
		s.basePath = base
		if err := serve(ctx, *listen, s); err != nil {
			fmt.Fprintf(stderr, "ip-scan: %v\n", err)
			return 1
		}
		return 0
	}
	if *onlyAlive || *onlyDead {
		opts.Show = func(alive bool) bool { return alive == *onlyAlive }
	}

	// The bar goes to stderr so it never mixes into the table, which may be
	// piped or redirected. It is drawn only when stderr is a terminal, so a
	// redirected stderr does not collect carriage-return redraws.
	var bar *progress
	if isTerminal(stderr) {
		bar = newProgress(stderr, len(addrs))
		opts.OnResult = bar.add
	}

	start := time.Now()
	results := scan(ctx, p, addrs, opts)
	if bar != nil {
		bar.clear()
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "ip-scan: interrupted")
		return 1
	}
	// The summary counts every address, not only the rows shown.
	shown := results
	if opts.Show != nil {
		shown = nil
		for _, r := range results {
			if opts.Show(r.Alive) {
				shown = append(shown, r)
			}
		}
	}
	writeTable(stdout, shown, !*noDNS, useColor(stdout))
	writeSummary(stderr, results, time.Since(start), useColor(stderr))
	return 0
}

// secondsOrDuration is a flag value that accepts a plain number of seconds
// ("2", "1.5") or a Go duration ("500ms", "3s").
type secondsOrDuration time.Duration

func (d *secondsOrDuration) String() string { return time.Duration(*d).String() }

func (d *secondsOrDuration) Set(s string) error {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		*d = secondsOrDuration(f * float64(time.Second))
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return errors.New("must be seconds or a duration such as 500ms")
	}
	*d = secondsOrDuration(v)
	return nil
}

// parseInterspersed parses flags that may appear before or after the
// positional arguments, which the flag package alone does not allow; "--"
// ends flag parsing.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		if consumed := len(args) - len(rest); consumed > 0 && args[consumed-1] == "--" {
			return append(pos, rest...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

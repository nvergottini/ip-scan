package main

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// dnsTimeout bounds each reverse lookup.
const dnsTimeout = 5 * time.Second

// Resolver does reverse DNS lookups; *net.Resolver satisfies it.
type Resolver interface {
	LookupAddr(ctx context.Context, addr string) ([]string, error)
}

// Options control a scan.
type Options struct {
	Count       int                   // echo requests per address
	Timeout     time.Duration         // wait for each reply
	Concurrency int                   // addresses probed at once
	Resolver    Resolver              // nil disables reverse DNS
	OnResult    func(Result)          // if set, called as each address finishes, from any goroutine
	Show        func(alive bool) bool // if set, addresses it rejects get no DNS lookup
}

// Result is the outcome for one address.
type Result struct {
	Addr  netip.Addr
	Alive bool
	FQDN  string // empty when there is no PTR record or DNS is disabled
}

// scan probes every address using up to opts.Concurrency workers and returns
// results in input order.
func scan(ctx context.Context, p Pinger, addrs []netip.Addr, opts Options) []Result {
	results := make([]Result, len(addrs))
	sem := make(chan struct{}, max(opts.Concurrency, 1))
	var wg sync.WaitGroup
	for i, a := range addrs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			r := Result{Addr: a, Alive: p.Ping(ctx, a, opts.Count, opts.Timeout)}
			if opts.Resolver != nil && ctx.Err() == nil && (opts.Show == nil || opts.Show(r.Alive)) {
				r.FQDN = lookup(ctx, opts.Resolver, a)
			}
			results[i] = r
			if opts.OnResult != nil {
				opts.OnResult(r)
			}
		}()
	}
	wg.Wait()
	return results
}

func lookup(ctx context.Context, r Resolver, a netip.Addr) string {
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	names, err := r.LookupAddr(ctx, a.String())
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(names[0], ".")
}

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```sh
go build -o ip-scan .                      # build (binary is gitignored)
go test ./...                              # all tests; no network needed
go test -run 'TestRunFilter$/-alive' .     # single test or subtest
go vet ./... && gofmt -l .                 # lint
GOOS=windows go vet .                      # type-check ansi_windows.go, which other platforms skip
./ip-scan 192.168.1.0/24 -alive            # run a scan
./ip-scan -serve -file subnets.sample.txt  # web server on :8080

podman build -t ip-scan .                  # image (runs go test while building)
podman run -d -p 8080:8080 --sysctl net.ipv4.ping_group_range="0 65535" -v ./subnets.sample.txt:/data/subnets.txt:ro,Z ip-scan
```

Real scans need an ICMP socket: on Linux, either a group within `net.ipv4.ping_group_range`, or root/`CAP_NET_RAW`.

## Architecture

Single `main` package, with only `golang.org/x/{net,sys,term}` as dependencies. Both modes share one pipeline: `parseTargets` (`targets.go`) turns a target string into an ordered address list, and `scan` (`scan.go`) pings and then reverse-resolves each address in a worker pool, returning results in input order. `run` (`main.go`) does the flag handling and either prints one scan (`output.go`, `progress.go`) or starts the web server (`serve.go`, with the page template in `page.go`).

Targets:

- `parseTargets` is the only gatekeeper for what may be scanned: at most 256 addresses, IPv4, all RFC 1918. The command line, the web form and the preset file all go through it, so the limits hold everywhere.
- A prefix shorter than /24 does not scan the whole network. It scans the /24 holding the address, and the prefix only determines which addresses are the real network and broadcast addresses to skip.
- The target syntax is described in several places that need to stay in step: the `parseTargets` comment, `usageText` in `main.go`, the README table, and `subnets.sample.txt`.
- Not every target is contiguous (`10.10.*.1`). `targetKey` (`presets.go`) handles both kinds; it identifies a target by the addresses it covers, so different spellings share a cache entry and match the same preset.

Pinging (`ping.go`): `newICMPPinger` tries an unprivileged `udp4` ICMP socket, then a raw one (raw only on Windows). The kernel rewrites the echo ID on unprivileged sockets, so the ID is checked only on raw sockets, which also see other processes' ICMP traffic.

Command-line output: the table goes to stdout; the progress bar and summary go to stderr. `writeTable` pads columns itself because `text/tabwriter` would count escape sequences. With `-alive`/`-dead`, `Options.Show` also skips DNS lookups for hidden rows, while the summary still counts every address. Exit codes: 0 if the scan completed (even with nothing alive), 1 if it could not run or was interrupted, 2 on usage errors.

Web server:

- The cache holds complete, unfiltered scans per `targetKey`; the `show` filter is applied when rendering, so the server's `Options.Show` and `OnResult` must stay nil. Scans without DNS get a separate key (suffix ` nodns`).
- `current` holds a per-entry lock while scanning, so simultaneous requests for one target share a scan. The lock is a channel so that waiting can be abandoned with the request context. Across targets, `sem` allows 4 scans at once and 16 more may queue; beyond that it returns `errBusy` (503 with `Retry-After`). A started scan is detached from the request and always finishes, filling the cache.
- `POST /refresh` forces a scan and redirects (303) to the page. View state (`target`, `show`, `dns=off`) lives in the query string, and every link, the refresh form and the redirect must carry it (`pageURL`).
- Links and redirects are relative so the page works behind a prefix-stripping proxy. `-base-path` only changes the patterns in `routes`; `/healthz` stays available at the root too.
- The preset file is checked at startup (exit 1 if invalid) and re-read on every page load; if it breaks later, the page shows the error and ad-hoc scans still work.
- The preset combo box is progressive enhancement: without JavaScript the list stays hidden and the field still works.

Container and releases: the Containerfile's `ENTRYPOINT` already includes `-serve -file /data/subnets.txt`; arguments to `podman run` are appended, and a repeated flag's last value wins. `serve` handles SIGTERM because the program is PID 1 there. Publishing a GitHub release runs `.github/workflows/release.yml`, which tests, cross-compiles six targets with `-X main.version=$TAG`, and uploads the archives.

## Tests

`run` takes the arguments, output writers and a `Pinger` (nil means real ICMP), so whole command lines can be tested in-process; pass `-no-dns` there, since `run` otherwise uses the system resolver. Reuse the existing fakes: `fakePinger`, `fakeResolver` and `fakeTerminal` (replaces the `isTerminal` and `terminalWidth` variables, so such tests cannot run in parallel) in `main_test.go`, and `testServer` (with a clock the test controls) and `blockingPinger` (for queueing and shared scans) in `serve_test.go`. Only `TestICMPLoopback` sends real pings, to 127.0.0.1, and it is skipped where ICMP sockets are not permitted.

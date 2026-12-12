# ip-scan

Ping-scans a private IPv4 subnet or address range, of up to 256 addresses (a /24), and lists each address as alive or dead, with its name from reverse DNS. It runs as a command-line tool or as a small web server, which can run in a container.

```
$ ip-scan 192.168.1.0/24 -alive
STATUS  IP ADDRESS     FQDN
alive   192.168.1.1    router.lan
alive   192.168.1.20   nas.lan
alive   192.168.1.42

254 addresses scanned in 8.1s: 3 alive, 251 dead
```

## Install

Download an archive for your platform from the [releases page](../../releases) (Linux, macOS and Windows; amd64 and arm64). Each archive contains the `ip-scan` program, this README, `LICENSE`, `THIRD_PARTY_NOTICES.txt` (licenses of the Go standard library and modules compiled in) and `subnets.sample.txt`. Verify downloads against the release's `checksums.txt`:

```sh
sha256sum -c --ignore-missing ip-scan_*_checksums.txt
```

The binaries are not signed. On macOS, if a downloaded binary is blocked, remove the quarantine flag with `xattr -d com.apple.quarantine ip-scan`.

Or, with Go 1.27 or later:

```sh
go install github.com/nvergottini/ip-scan@latest
```

This puts `ip-scan` in `$(go env GOPATH)/bin` (usually `~/go/bin`), which should be on your `PATH`.

Either way, on Linux you may need to grant ping permission to the installed binary (see [Permissions](#permissions)).

To build from a clone instead:

```sh
go build -o ip-scan .
GOOS=windows GOARCH=amd64 go build -o ip-scan.exe .   # cross-compile for Windows
```

## Permissions

ip-scan sends ICMP echo requests itself rather than running the system `ping` command. It needs one of the following:

- **Unprivileged ICMP sockets.** These are available by default on macOS. On Linux, your group must be within the `net.ipv4.ping_group_range` sysctl. Many distributions allow all groups:

  ```sh
  cat /proc/sys/net/ipv4/ping_group_range                # "0 2147483647" allows everyone
  sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"
  ```

- **Raw sockets.** Run as root, or give the binary the capability once:

  ```sh
  sudo setcap cap_net_raw+ep ./ip-scan
  ```

ip-scan tries unprivileged sockets first, then raw sockets. If neither can be opened, it prints instructions for the current system and exits with status 1.

### Windows

Windows has no unprivileged ICMP sockets, so ip-scan must be run from an elevated prompt: right-click Windows Terminal, Command Prompt or PowerShell and choose **Run as administrator**.

The Windows build compiles, but it has not been tested on Windows.

## Usage

```
ip-scan [options] TARGET
```

Options may appear before or after the target. `--` ends the options.

### Targets

| Form                         | Example                     | Addresses scanned            |
|------------------------------|-----------------------------|------------------------------|
| Single address               | `192.168.1.10`              | 1                            |
| Subnet, /24 to /32           | `192.168.1.0/24`            | 254 (see below)              |
| /24 of a larger network      | `192.168.1.0/22`            | 255 or 256 (see below)       |
| Range                        | `192.168.1.10-192.168.1.50` | 41                           |
| Range by last octet          | `192.168.1.10-50`           | 41                           |
| Wildcard third octet         | `10.10.*.1`                 | 256                          |
| Range in the third octet     | `10.10.1-100.1`             | 100                          |

- For subnets of /30 and larger, the network and broadcast addresses are skipped. A /31 or /32 includes every address.
- When the network is larger than a /24, write it with its real prefix length, the way `ip addr` shows an interface address. ip-scan scans the /24 that contains the address and skips only the whole network's network and broadcast addresses, so `.0` and `.255` are scanned when they are ordinary hosts. In the network `192.168.0.0/22`, `192.168.1.0/22` scans all 256 addresses from 192.168.1.0 to 192.168.1.255, `192.168.0.0/22` skips 192.168.0.0, and `192.168.3.0/22` skips 192.168.3.255. The whole network must be private.
- A range may cross a /24 boundary as long as it has no more than 256 addresses.
- The third-octet forms keep the last octet fixed and vary the third, which finds the same host (such as each site's gateway at `.1`) across many /24 networks. `10.10.*.1` scans 10.10.0.1, 10.10.1.1, and so on up to 10.10.255.1; `10.10.1-100.1` scans 10.10.1.1 to 10.10.100.1. Every address is scanned exactly as written, including a last octet of `0` or `255`.
- Every address must be private, in one of the [RFC 1918](https://www.rfc-editor.org/rfc/rfc1918) blocks: `10.0.0.0/8`, `172.16.0.0/12` or `192.168.0.0/16`. Public addresses, loopback (`127.0.0.0/8`), link-local (`169.254.0.0/16`) and carrier-grade NAT (`100.64.0.0/10`) addresses are rejected, and so is a range that runs past the end of a private block.
- Ranges of more than 256 addresses and IPv6 addresses are rejected.

### Options

| Option             | Default | Description |
|--------------------|---------|-------------|
| `-count N`         | 2       | Ping attempts per address. An address is alive as soon as one reply arrives. |
| `-timeout T`       | 1s      | How long to wait for each reply, in seconds (`2`, `1.5`) or as a duration (`500ms`). |
| `-concurrency N`   | 64      | How many addresses are pinged at once. |
| `-no-dns`          | off     | Skip reverse DNS lookups and leave out the FQDN column. |
| `-alive`           | off     | Show only alive addresses. |
| `-dead`            | off     | Show only dead addresses. Cannot be combined with `-alive`. |
| `-version`         |         | Print the version and exit. |
| `-serve`           | off     | Run the [web server](#web-server) instead of scanning a target. |
| `-listen ADDR`     | `:8080` | Address for `-serve` to listen on. |
| `-base-path PATH`  | `/`     | URL path for `-serve` to serve the page under, such as `/ip-scan`. See [Base path](#base-path). |
| `-file FILE`       |         | File of saved targets suggested on the web page. Needs `-serve`. |
| `-cache-ttl D`     | 15m     | How long `-serve` reuses a target's results (`30m`, `1h`). `0` scans on every page load. |

A dead address takes `count × timeout` to scan, which is 2 seconds with the defaults, so a /24 of mostly dead addresses takes about 8 seconds. On a local network, where replies arrive within milliseconds, you can scan faster by lowering the timeout or raising the concurrency:

```sh
ip-scan -timeout 500ms -concurrency 256 192.168.1.0/24   # about 1 second
```

Over a VPN or other slow link, raise the timeout instead (`-timeout 2`) so that slow replies are not counted as dead. Very high concurrency also means that many reverse DNS lookups at once; if FQDNs go missing, lower it or use `-no-dns`.

## Output

The table is written to stdout in address order. The summary line goes to stderr, so redirecting or piping stdout captures only the table.

- **FQDN:** reverse DNS is looked up for every row that is shown, including dead addresses, because a host can have a DNS entry while it is down. With `-alive` or `-dead`, hidden rows are not looked up.
- **Summary:** it counts every address scanned, not only the rows shown.
- **Terminal output:**
  - When stdout is a terminal, each row starts with a green (alive) or red (dead) dot, the header is bold, and dead rows are gray.
  - When stderr is a terminal, a progress bar is shown during the scan, and the counts in the summary are colored.
  - Set `NO_COLOR` (or `TERM=dumb`) to turn off color.
  - On Windows, ip-scan turns on color support in the console when it starts. Windows Terminal already has it on. If the console cannot turn it on (consoles older than Windows 10), the output is plain, without color or a progress bar.

## Web server

```sh
ip-scan -serve -file subnets.txt
```

This serves a page on port 8080 (change it with `-listen`). The page has:

- One field for the target: an address, subnet or range, with the same rules as on the command line. A rejected target is shown as an error on the page.
- With `-file`, the field becomes a combo box listing the saved targets with their comments:
  - Click the field, its arrow, or press the down arrow to open the list.
  - Typing filters the list by subnet or comment.
  - Picking a saved target (click, or arrow keys and Enter) scans it right away. A typed target is scanned when you press Enter or **Scan**.
  - Without JavaScript, the field works on its own and the list is not shown.
- A **Skip DNS lookups** checkbox under the field, for a faster scan without names. The FQDN column stays, empty, and the summary says DNS lookups were skipped. The choice is kept in the page address, its links and **Refresh**. Results with and without DNS are cached separately. When the server runs with `-no-dns`, the checkbox is not shown and the FQDN column is left out.
- The results, laid out like the terminal output: a green or red dot per row, with dead rows in gray. Links above the table show all, only alive, or only dead addresses, with counts.
- A **Refresh** button that scans the target again.

Each line of the file is a target, optionally followed by a comma and a comment that is shown next to it in the list. Blank lines and lines starting with `#` are skipped. See [`subnets.sample.txt`](subnets.sample.txt):

```
192.168.1.0/24, Home LAN
192.168.1.1, Router
10.0.10.1-50, Lab servers
```

- **Checking the file:** it is read once at startup, and the server does not start if a line is invalid (exit status 1). The file is then re-read on every page load, so edits show up without a restart. If a later edit breaks it, the page shows the error and ad-hoc scans still work.
- **Caching:** results are cached per target for `-cache-ttl` (15 minutes by default). Targets written differently but covering the same addresses, such as `192.168.1.0/24` and `192.168.1.1-254`, share results.
- **Scans:** a scan runs while the page loads, so a /24 takes a few seconds. People who load the same target at the same time share one scan, and at most 4 targets are scanned at once. Up to 16 more scans wait for a free slot; beyond that the page says the server is busy (HTTP 503 with `Retry-After`). A request that is still waiting when its browser gives up is dropped without scanning, but a scan that has started always finishes and fills the cache.
- **Access:** the server has no login of its own, and anyone who can reach it can map the private networks it can reach. Put it behind an authenticating reverse proxy such as [OAuth2 Proxy](https://oauth2-proxy.github.io/oauth2-proxy/), or keep it on a trusted network.
- **Other options:** `-count`, `-timeout`, `-concurrency` and `-no-dns` apply to the server's scans. `-alive` and `-dead` do not; use the links on the page instead.
- **Other endpoints:** `GET /healthz` returns `ok` for liveness checks.

### Base path

By default the page is served at `/`. To serve it under another path, for example behind a reverse proxy that forwards `https://tools.example.com/ip-scan/` to the server without removing `/ip-scan`, use `-base-path`:

```sh
ip-scan -serve -file subnets.txt -base-path /ip-scan
```

The page is then at `http://localhost:8080/ip-scan/`. `/ip-scan` without the trailing slash redirects there, and everything else outside `/ip-scan/` returns 404. The health check answers at both `/ip-scan/healthz` and `/healthz`, so a health check that calls the server directly works either way.

The path may contain letters, digits, `-`, `.`, `_`, `~` and `/`.

If your proxy removes the prefix before forwarding, you don't need `-base-path`: the page's links and redirects are relative, so it works under any prefix as long as the address ends with a slash.

## Container

The [`Containerfile`](Containerfile) builds a small image (distroless, non-root) that runs the web server with the subnet file at `/data/subnets.txt`:

```sh
podman build -t ip-scan --build-arg VERSION=v1.2.3 .
podman run -d --name ip-scan -p 8080:8080 \
  --sysctl net.ipv4.ping_group_range="0 65535" \
  -v ./subnets.txt:/data/subnets.txt:ro,Z \
  ip-scan
```

Then open http://localhost:8080/.

- **`--sysctl` is required.** The program runs as a non-root user (group 65532), and Podman's default only allows group 0 to send pings. Rootless Podman rejects a range beyond the container's groups, which are usually 0–65535.
- **Editing the subnet file:** a single-file mount stays attached to the file that was there when the container started. Many editors save by writing a new file and renaming it over the old one. The container then keeps serving the old version until you run `podman restart ip-scan`. Editing in place avoids this, for example `echo "10.0.0.0/24, Office" >> subnets.txt`.
- **Options:** options after the image name are passed to ip-scan, for example `ip-scan -cache-ttl 30m -no-dns`. To run without a subnet file, add `-file ''`.
- **Networking:** with Podman's default networking, pings and DNS lookups go out through the host, so the container can scan whatever the host can reach.
- **Host's own address:** in a scan, the host's own address shows the container's hostname as its FQDN. Set one with `--hostname`.
- The build runs the tests, and the build argument `VERSION` sets what `-version` reports (otherwise `dev`).

## Exit status

| Status | Meaning |
|--------|---------|
| 0      | The scan completed, whether or not any address was alive. |
| 1      | No ICMP socket could be opened, the scan was interrupted, the subnet file is invalid, or the web server could not start. |
| 2      | Invalid options or target. |

## Releases

Publishing a GitHub release runs [`.github/workflows/release.yml`](.github/workflows/release.yml). It runs the tests, builds static binaries for six platforms from the release's tag (with the tag as the `-version`), and attaches them to the release with a checksums file. To rebuild an existing release, run the **Release** workflow manually from the Actions tab and enter its tag; existing files are replaced.

A build without a release tag reports the version Go recorded: the module version for `go install ...@v1.2.3`, or a pseudo-version with the git commit for a build from a clone.

## Development

```sh
go test ./...              # tests
go vet ./... && gofmt -l . # lint
```

Most tests use a fake pinger and resolver, so they need no network access. One test pings 127.0.0.1 for real and is skipped where ICMP sockets are not permitted.

## License

MIT. See [LICENSE](LICENSE).

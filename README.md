# ip-scan

Ping-scans a private IPv4 subnet or address range, of up to 256 addresses (a /24), and lists each address as alive or dead, with its name from reverse DNS.

```
$ ip-scan 192.168.1.0/24 -alive
STATUS  IP ADDRESS     FQDN
alive   192.168.1.1    router.lan
alive   192.168.1.20   nas.lan
alive   192.168.1.42

254 addresses scanned in 8.1s: 3 alive, 251 dead
```

## Install

Download an archive for your platform from the [releases page](../../releases) (Linux, macOS and Windows; amd64 and arm64). Each archive contains the `ip-scan` program and this README. Verify downloads against the release's `checksums.txt`:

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
| Range                        | `192.168.1.10-192.168.1.50` | 41                           |
| Range by last octet          | `192.168.1.10-50`           | 41                           |

- For subnets of /30 and larger, the network and broadcast addresses are skipped. A /31 or /32 includes every address.
- A range may cross a /24 boundary as long as it has no more than 256 addresses.
- Every address must be private, in one of the [RFC 1918](https://www.rfc-editor.org/rfc/rfc1918) blocks: `10.0.0.0/8`, `172.16.0.0/12` or `192.168.0.0/16`. Public addresses, loopback (`127.0.0.0/8`), link-local (`169.254.0.0/16`) and carrier-grade NAT (`100.64.0.0/10`) addresses are rejected, and so is a range that runs past the end of a private block.
- Larger targets and IPv6 addresses are rejected.

### Options

| Option             | Default | Description |
|--------------------|---------|-------------|
| `-count N`         | 2       | Ping attempts per address. An address is alive as soon as one reply arrives. |
| `-timeout T`       | 1s      | How long to wait for each reply, in seconds (`2`, `1.5`) or as a duration (`500ms`). |
| `-concurrency N`   | 64      | How many addresses are pinged at once. |
| `-no-dns`          | off     | Skip reverse DNS lookups and leave out the FQDN column. |
| `-alive`           | off     | Show only alive addresses. |
| `-dead`            | off     | Show only dead addresses. Cannot be combined with `-alive`. |
| `-version`        |         | Print the version and exit. |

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

## Exit status

| Status | Meaning |
|--------|---------|
| 0      | The scan completed, whether or not any address was alive. |
| 1      | No ICMP socket could be opened, or the scan was interrupted. |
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

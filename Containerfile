# Build:  podman build -t ip-scan --build-arg VERSION=v1.2.3 .
# Run:    podman run -d --name ip-scan -p 8080:8080 \
#           --sysctl net.ipv4.ping_group_range="0 65535" \
#           -v ./subnets.txt:/data/subnets.txt:ro,Z ip-scan
# Then open http://localhost:8080/
#
# The --sysctl option lets the program, which runs as a non-root user (group
# 65532), send pings; Podman's default allows only group 0 (root). Rootless
# Podman rejects a range beyond the container's mapped groups, usually 0-65535.
#
# Options given after the image name are passed to ip-scan, e.g.
#   podman run ... ip-scan -timeout 2 -cache-ttl 30m -no-dns
# Without a subnet file, add -file '' to run with only the ad-hoc field.
#
# Results are cached per target for 15 minutes (-cache-ttl) and the page has a
# "Refresh" button. The subnet file is re-read on every page load, but a
# single-file mount stays attached to the original file: if an editor saves by
# replacing the file, run "podman restart ip-scan" to pick up the change.

FROM docker.io/library/golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
ARG VERSION=dev
RUN go test ./... && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ip-scan .

# distroless/static has a non-root user and nothing else.
FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/ip-scan /usr/local/bin/ip-scan
EXPOSE 8080
USER nonroot
# Options from "podman run" are appended to these; a repeated option's last
# value wins, so even -file and -listen can be overridden.
ENTRYPOINT ["/usr/local/bin/ip-scan", "-serve", "-file", "/data/subnets.txt"]

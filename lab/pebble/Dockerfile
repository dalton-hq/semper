# Pebble, Let's Encrypt's test ACME server, and its test DNS server
# (DECISIONS 236), built from their Go source at v2.10.3. The Go checksum
# database checks the source, so this pin is as strict as an image digest,
# and it needs no registry but Docker Hub's golang image, which the relay's
# own Dockerfile already uses.
FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ENV CGO_ENABLED=0
RUN go install -trimpath -ldflags '-s -w' github.com/letsencrypt/pebble/v2/cmd/pebble@v2.10.3 \
	&& go install -trimpath -ldflags '-s -w' github.com/letsencrypt/pebble/v2/cmd/pebble-challtestsrv@v2.10.3

# Nothing but the two programs. Pebble reads its certificate and settings
# from the lab's home, mounted at /lab.
FROM scratch
COPY --from=build /go/bin/pebble /go/bin/pebble-challtestsrv /
USER 65532:65532

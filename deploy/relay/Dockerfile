# The Semper relay (DECISIONS 228, 229). Built from the repository root:
#   docker compose -f deploy/relay/compose.yaml build
# The Go version is go.mod's; cmd/semper-relay/main_test.go checks it.
FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/semper-relay ./cmd/semper-relay
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o /out/semper-relay ./cmd/semper-relay \
	&& mkdir -p /out/var/lib/semper-relay/certs /out/etc/semper-relay

# Nothing but the binary, the roots it needs to reach Let's Encrypt, and its
# two folders. It runs as a user with no shell and no home.
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /out/var/lib/semper-relay /var/lib/semper-relay
COPY --from=build /out/etc/semper-relay /etc/semper-relay
COPY --from=build /out/semper-relay /semper-relay
USER 65532:65532
EXPOSE 443 80
ENTRYPOINT ["/semper-relay"]

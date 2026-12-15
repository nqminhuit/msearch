FROM docker.io/library/golang:1.26.1-trixie@sha256:03b6aaab8e80cfb1d42bc33e5190c7e78e1e6ea5a431942843f26f50ad7920a8 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# make build supplies CGO_ENABLED=1 and the sqlite_fts5 tag
RUN GOFLAGS=-trimpath make build && mkdir /out-data

FROM gcr.io/distroless/base-debian13:nonroot@sha256:e2508693f5a5a05b62823d9eb634ebd8038a2d38cfc5eb810036d84d53dae8f4
COPY --from=build /src/bin/hymn* /src/bin/arcingest /src/bin/arcindex /usr/local/bin/
COPY --from=build --chown=65532:65532 /out-data /data
USER 65532:65532
WORKDIR /data
VOLUME /data
EXPOSE 8080
# The non-loopback listen address appears only here; the binary default stays loopback.
ENTRYPOINT ["/usr/local/bin/hymnserve"]
CMD ["-index", "/data/search.sqlite", "-listen", "0.0.0.0:8080"]

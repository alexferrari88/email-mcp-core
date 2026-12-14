FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY LICENSE ./LICENSE
COPY scripts/third-party-notices.sh ./scripts/
COPY deploy/compose/ca-certificates-notice.txt ./deploy/compose/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -mod=readonly -trimpath \
    -ldflags="-s -w -X main.version=$VERSION" -o /out/email-mcp-core ./cmd/email-mcp-core \
    && mkdir /out/licenses \
    && cp LICENSE deploy/compose/ca-certificates-notice.txt /out/licenses/ \
    && CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" sh scripts/third-party-notices.sh \
    > /out/licenses/THIRD_PARTY_NOTICES.txt

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/email-mcp-core /email-mcp-core
COPY --from=build /out/licenses /licenses
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/email-mcp-core"]
CMD ["stdio", "-config", "/etc/email-mcp-core/config.json"]

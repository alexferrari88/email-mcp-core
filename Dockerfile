FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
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

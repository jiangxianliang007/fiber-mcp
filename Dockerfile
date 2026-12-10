FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS
ARG TARGETARCH
ARG FIBER_MCP_VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-X github.com/jiangxianliang007/fiber-mcp/internal/fiber.Version=$FIBER_MCP_VERSION" -o /out/fiber-mcp ./cmd/fiber-mcp

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/fiber-mcp /fiber-mcp
USER 65532:65532
EXPOSE 8765
ENTRYPOINT ["/fiber-mcp"]

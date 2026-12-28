# The build runs on the machine's own platform and cross-compiles for the target.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY gen gen
COPY internal internal
ARG SERVICE TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /service ./cmd/${SERVICE}

FROM gcr.io/distroless/static:nonroot
# Links the package on GHCR to this repository.
LABEL org.opencontainers.image.source="https://github.com/samuka7abr/larica"
COPY --from=build /service /service
ENTRYPOINT ["/service"]

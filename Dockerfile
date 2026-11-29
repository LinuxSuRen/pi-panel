# syntax=docker/dockerfile:1

FROM golang:1.26-bookworm AS build
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN mkdir -p /out/empty-data
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
    -o /out/pi-panel .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build --chown=65532:65532 /out/pi-panel /pi-panel
COPY --from=build --chown=65532:65532 /out/empty-data /data
VOLUME ["/data"]
EXPOSE 8090
ENTRYPOINT ["/pi-panel", "serve", "--listen", "0.0.0.0:8090", "--data-dir", "/data"]

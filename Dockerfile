# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/niemandsland ./cmd/niemandsland

FROM alpine:3
RUN apk add --no-cache ca-certificates \
 && adduser -D -u 10001 -h /data app \
 && mkdir -p /data && chown app:app /data
COPY --from=build /out/niemandsland /usr/local/bin/niemandsland
USER app
WORKDIR /data
EXPOSE 8443
ENV NL_ADDR=0.0.0.0:8443 \
    NL_DATA=/data
ENTRYPOINT ["/usr/local/bin/niemandsland"]

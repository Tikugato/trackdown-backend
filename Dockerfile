FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/trackdown ./cmd/trackdown

FROM alpine:3.22
RUN apk add --no-cache ca-certificates wget ffmpeg && adduser -D -u 10001 trackdown
COPY --from=build /out/trackdown /usr/local/bin/trackdown
RUN mkdir -p /data/audio /data/avatars && chown -R trackdown:trackdown /data
ENV AUDIO_CACHE_DIR=/data/audio
ENV AVATAR_CACHE_DIR=/data/avatars
VOLUME /data/audio
VOLUME /data/avatars
USER trackdown
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget --quiet --spider http://127.0.0.1:8080/health || exit 1
ENTRYPOINT ["trackdown"]

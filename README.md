# Trackdown backend

Go service behind Trackdown, a multiplayer music guessing game. A clip plays from a random point in a song and everyone races to name it in chat.

## Running it

Everything runs in Docker, including the database.

```
docker compose up --build
curl localhost:8080/health
```

That brings up Postgres, applies migrations and serves the API on `:8080`. Postgres is published on host port 55432 so it does not fight anything already sitting on 5432.

To run the binary directly against that same Postgres, bring up the database on its own and point the environment at it. `.env.example` has the values.

```
docker compose up -d postgres
go run ./cmd/trackdown
```

## Configuration

Read from the environment at boot. The process refuses to start if any of it is wrong, and it reports every problem at once rather than one per restart.

| Variable | Required | Default | Notes |
|----------|----------|---------|-------|
| `DATABASE_URL` | yes | | Postgres connection string |
| `LISTEN_ADDR` | no | `:8080` | host:port |
| `ENVIRONMENT` | no | `development` | `development` or `production`, picks text or JSON logs |
| `LOG_LEVEL` | no | `info` | `debug`, `info`, `warn` or `error` |

## Layout

```
cmd/trackdown      entrypoint, wiring, shutdown
internal/config    env loading and validation
internal/db        pool and migration runner
internal/transport websocket protocol and http handlers
migrations         goose sql migrations, embedded in the binary
```

## Tests

```
go test ./...
```

The race detector needs cgo, and Windows has no C compiler by default, so run that pass in a container instead.

```
docker run --rm -v "$PWD":/src -w /src golang:1.27 go test -race ./...
```

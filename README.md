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
| `CATALOGUE_SYNC_ENABLED` | no | `true` | Turns the ranked catalogue sync off entirely, for every source |
| `CATALOGUE_INCREMENTAL_INTERVAL` | no | `1h` | How often to walk newly ranked maps |
| `CATALOGUE_RECONCILE_INTERVAL` | no | `24h` | How often to do a full pass and delist what left |
| `UPSTREAM_USER_AGENT` | no | `Trackdown/0.1 (+https://tikugato.dev)` | Sent to ScoreSaber, BeatLeader, AccSaber and BeatSaver |
| `UPSTREAM_MIN_INTERVAL` | no | `250ms` | Minimum gap between upstream requests |
| `AUDIO_CACHE_DIR` | no | `data/audio` | Where transcoded Opus is cached |
| `AUDIO_CACHE_MAX_MB` | no | `1024` | LRU cap, roughly 660 songs |
| `ROUND_LEAD_IN` | no | `1500ms` | Gap between a round starting and audio playing, so clients can preload |
| `CLIP_TOKEN_TTL` | no | `2m` | How long a clip url stays valid |
| `CLIP_TOKEN_SECRET` | no | random per boot | Set it to keep clip urls valid across restarts |
| `ALLOWED_ORIGINS` | no | `*` | Comma separated origins for CORS, websocket upgrades and the origin check on writes |
| `EMPTY_LOBBY_GRACE` | no | `1m` | How long an empty lobby is held open for reconnects before closing |
| `MESSAGE_RETENTION` | no | `720h` | How long guesses are kept before the nightly delete |
| `MAINTENANCE_INTERVAL` | no | `24h` | How often partitions, retention, guest scrubbing and session expiry run |
| `DISCORD_CLIENT_ID` | no | | Set it with the secret to turn Discord login on |
| `DISCORD_CLIENT_SECRET` | no | | The other half. Setting one without the other refuses to boot |
| `DISCORD_REDIRECT_URL` | with Discord | | Comma separated callbacks, one per `AUTH_RETURN_URL` site in the same order. Every one of them has to be registered on the Discord app |
| `AUTH_RETURN_URL` | with Discord | | Comma separated sites a login may land on. The first is the default, and nothing outside the list is ever redirected to |
| `AUTH_COOKIE_DOMAIN` | no | host only | Set it only when the cookie has to cover more than the API host, and never when the sites sit on different domains, since one domain cannot cover both |
| `AUTH_SESSION_LIFE` | no | `720h` | How long a login lasts |
| `AVATAR_CACHE_DIR` | no | `data/avatars` | Where mirrored Discord avatars are kept |

## Endpoints

| Path | What it does |
|------|--------------|
| `GET /health` | Liveness, database and catalogue readiness |
| `GET /ws` | The game protocol, one typed envelope per message |
| `GET /clip/{token}` | Opaque expiring audio, scoped to one lobby, round and player |
| `GET /autocomplete?q=` | Top 10 title matches, minimum 3 characters, rate limited |
| `GET /pools` | Public, non-empty pools a lobby can draw from |
| `POST /pools/count` | How many songs each pool would draw from under a set of filters, rate limited per IP |
| `GET /pools/{id}/leaderboard` | Ranked standings, guests excluded |
| `GET /leaderboards` | Points and fastest-solve boards, filterable by time, pools, hints, rules, song, search and `friends=1` |
| `GET /players/{id}` | A Discord player's profile and stats under the same filters |
| `GET /daily/standings` | Daily challenge standings, same filters plus `within=<clip ms>` and `friends=1` |
| `GET /daily/distribution?pool=<id>` | How many finished today's daily at each clip length, plus a missed count |
| `GET /daily/history` | Your past dailies, newest first, with the days you never played, same pool and time filters |
| `GET /players?search=` | Discord players by name, for adding friends |
| `GET /friends` | Your friends with live presence, plus pending requests both ways |
| `POST /friends/{id}` | Send a request, or accept one that was waiting |
| `DELETE /friends/{id}` | Decline, cancel or unfriend, whichever applies |
| `PUT /account/settings` | `{ "friends_can_join": bool }`, whether friends may see and join your lobby |
| `GET /cover/{token}` | Blurred cover art for a spent cover hint |
| `GET /avatar/{key}` | A mirrored Discord avatar, addressed by content hash |
| `GET /metrics` | Lobbies, sessions, audio cache and ingest queue depth as JSON |
| `GET /auth/me` | Who the session cookie belongs to, or a guest |
| `GET /auth/discord/login` | Starts the Discord flow, refused while seated in a lobby |
| `GET /auth/discord/callback` | Finishes it and sets the session cookie |
| `POST /auth/logout` | Revokes the session and clears the cookie |

## Layout

```
cmd/trackdown      entrypoint, wiring, shutdown
internal/config    env loading and validation
internal/db        pool, migration runner and the query layer
internal/dbtest    throwaway databases for tests
internal/catalogue  ranked sources (scoresaber, beatleader, accsaber), beatsaver client, sync jobs, the picker
internal/audio      ingest worker, cache, clip cutting
internal/avatars    mirrored discord avatars, ingested at login
internal/covers     blurred cover art for the cover hint
internal/daily      the daily challenge, one track per pool per day on a growing clip ladder
internal/friends    friend requests, the joinable setting, friend search
internal/history    game history, rollups, nightly jobs
internal/media      shared ffmpeg helpers and byte cache
internal/matching   normalization, aliases, guess evaluation
internal/auth       discord oauth, sessions and the Principal seam
internal/transport  websocket protocol and http handlers
migrations         goose sql migrations, embedded in the binary
```

## Tests

```
go test ./...
```

The catalogue tests need a throwaway database and skip without one. They truncate what they touch, so never point this at a database you care about.

```
docker compose up -d postgres
TEST_DATABASE_URL=postgres://trackdown:trackdown@localhost:55432/trackdown_test go test ./...
```

Each package gets its own database derived from that name, so packages running in parallel cannot truncate each other.

ffmpeg must be on PATH; the audio tests skip without it.

The race detector needs cgo, and Windows has no C compiler by default, so run that pass in a container instead.

```
docker run --rm -v "$PWD":/src -w /src golang:1.27 go test -race ./...
```

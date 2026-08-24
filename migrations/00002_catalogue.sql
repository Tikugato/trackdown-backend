-- +goose Up
CREATE TABLE asset (
    id uuid PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('song_cover', 'pool_art', 'avatar')),
    source_url text,
    cdn_path text,
    checksum text UNIQUE,
    mime_type text,
    byte_size integer CHECK (byte_size > 0),
    width integer CHECK (width > 0),
    height integer CHECK (height > 0),
    mirrored_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (source_url IS NOT NULL OR cdn_path IS NOT NULL),
    CHECK ((mirrored_at IS NULL) = (cdn_path IS NULL))
);

CREATE TABLE artist (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    name_normalized text NOT NULL UNIQUE
);

CREATE TABLE mapper (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    name_normalized text NOT NULL UNIQUE
);

CREATE TABLE song (
    id uuid PRIMARY KEY,
    audio_hash text UNIQUE,
    beatsaver_id text,
    title text NOT NULL,
    subtitle text,
    artist_id uuid NOT NULL REFERENCES artist (id),
    mapper_id uuid REFERENCES mapper (id),
    cover_asset_id uuid REFERENCES asset (id),
    bpm numeric CHECK (bpm > 0),
    duration_ms integer NOT NULL CHECK (duration_ms > 0),
    audio_cached boolean NOT NULL DEFAULT false,
    audio_cached_at timestamptz,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    CHECK (audio_cached = (audio_cached_at IS NOT NULL))
);

CREATE INDEX song_artist_idx ON song (artist_id);

CREATE TABLE song_source (
    id uuid PRIMARY KEY,
    song_id uuid NOT NULL REFERENCES song (id),
    source_id uuid NOT NULL REFERENCES source (id),
    external_id text NOT NULL,
    is_current boolean NOT NULL DEFAULT true,
    first_listed_at timestamptz NOT NULL DEFAULT now(),
    delisted_at timestamptz,
    UNIQUE (source_id, external_id),
    CHECK (is_current = (delisted_at IS NULL))
);

CREATE INDEX song_source_song_idx ON song_source (song_id);
CREATE INDEX song_source_current_idx ON song_source (source_id) WHERE is_current;

CREATE TABLE song_alias (
    id uuid PRIMARY KEY,
    song_id uuid NOT NULL REFERENCES song (id) ON DELETE CASCADE,
    alias_normalized text NOT NULL,
    source text NOT NULL CHECK (source IN ('title', 'subtitle', 'artist_title', 'romanization', 'manual')),
    UNIQUE (song_id, alias_normalized)
);

CREATE INDEX song_alias_lookup_idx ON song_alias (alias_normalized);

CREATE TABLE song_stat (
    song_id uuid PRIMARY KEY REFERENCES song (id) ON DELETE CASCADE,
    rounds_played integer NOT NULL DEFAULT 0,
    rounds_solved integer NOT NULL DEFAULT 0,
    total_guesses integer NOT NULL DEFAULT 0,
    sum_speed numeric NOT NULL DEFAULT 0,
    fastest_solve_ms integer CHECK (fastest_solve_ms >= 0),
    hints_used integer NOT NULL DEFAULT 0,
    last_played_at timestamptz
);

-- +goose Down
DROP TABLE song_stat;
DROP TABLE song_alias;
DROP TABLE song_source;
DROP TABLE song;
DROP TABLE mapper;
DROP TABLE artist;
DROP TABLE asset;

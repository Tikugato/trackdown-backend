-- +goose Up
CREATE TABLE pool (
    id uuid PRIMARY KEY,
    slug text NOT NULL UNIQUE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    kind text NOT NULL CHECK (kind IN ('ranked', 'curated', 'user')),
    source_id uuid REFERENCES source (id),
    owner_player_id uuid REFERENCES player (id),
    art_asset_id uuid REFERENCES asset (id),
    is_public boolean NOT NULL DEFAULT true,
    is_rankable boolean NOT NULL DEFAULT false,
    song_count integer NOT NULL DEFAULT 0 CHECK (song_count >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'user') = (owner_player_id IS NOT NULL)),
    CHECK ((kind = 'ranked') = (source_id IS NOT NULL))
);

CREATE TABLE pool_song (
    pool_id uuid NOT NULL REFERENCES pool (id) ON DELETE CASCADE,
    song_id uuid NOT NULL REFERENCES song (id),
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (pool_id, song_id)
);

CREATE INDEX pool_song_song_idx ON pool_song (song_id);

-- +goose Down
DROP TABLE pool_song;
DROP TABLE pool;

-- +goose Up
CREATE TABLE player (
    id uuid PRIMARY KEY,
    display_name text NOT NULL,
    discord_user_id text UNIQUE,
    discord_username text,
    discord_avatar_hash text,
    avatar_asset_id uuid REFERENCES asset (id),
    is_guest boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, is_guest),
    CHECK (NOT is_guest OR discord_user_id IS NULL)
);

CREATE TABLE player_session (
    id uuid PRIMARY KEY,
    player_id uuid NOT NULL REFERENCES player (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    user_agent text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX player_session_player_idx ON player_session (player_id);
CREATE INDEX player_session_expiry_idx ON player_session (expires_at);

-- +goose Down
DROP TABLE player_session;
DROP TABLE player;

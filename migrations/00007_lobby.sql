-- +goose Up
CREATE TABLE lobby (
    id uuid PRIMARY KEY,
    code text NOT NULL CHECK (code ~ '^[A-Z0-9]{4}$'),
    host_player_id uuid NOT NULL REFERENCES player (id),
    mode text NOT NULL CHECK (mode IN ('bolt', 'race')),
    guess_time_ms integer NOT NULL CHECK (guess_time_ms > 0),
    clip_length_ms integer NOT NULL CHECK (clip_length_ms > 0),
    points_to_win integer NOT NULL CHECK (points_to_win > 0),
    max_rounds integer NOT NULL CHECK (max_rounds > 0),
    multi_select_enabled boolean NOT NULL DEFAULT false,
    hints_enabled boolean NOT NULL DEFAULT true,
    is_public boolean NOT NULL DEFAULT false,
    status text NOT NULL CHECK (status IN ('open', 'playing', 'closed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    CHECK ((status = 'closed') = (closed_at IS NOT NULL))
);

CREATE UNIQUE INDEX lobby_live_code_key ON lobby (code) WHERE status <> 'closed';
CREATE INDEX lobby_public_idx ON lobby (created_at DESC) WHERE is_public AND status <> 'closed';

CREATE TABLE lobby_pool (
    lobby_id uuid NOT NULL REFERENCES lobby (id) ON DELETE CASCADE,
    pool_id uuid NOT NULL REFERENCES pool (id),
    PRIMARY KEY (lobby_id, pool_id)
);

CREATE TABLE lobby_membership (
    id uuid PRIMARY KEY,
    lobby_id uuid NOT NULL REFERENCES lobby (id),
    player_id uuid NOT NULL REFERENCES player (id),
    joined_at timestamptz NOT NULL DEFAULT now(),
    left_at timestamptz,
    leave_reason text CHECK (leave_reason IN ('left', 'kicked', 'disconnected', 'closed')),
    CHECK ((left_at IS NULL) = (leave_reason IS NULL))
);

CREATE INDEX lobby_membership_lobby_idx ON lobby_membership (lobby_id);
CREATE INDEX lobby_membership_player_idx ON lobby_membership (player_id);

CREATE TABLE lobby_event (
    id uuid NOT NULL,
    lobby_id uuid NOT NULL REFERENCES lobby (id),
    player_id uuid REFERENCES player (id),
    kind text NOT NULL CHECK (kind IN ('settings_changed', 'kick', 'host_transfer', 'reconnect', 'pool_changed')),
    detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX lobby_event_lobby_idx ON lobby_event (lobby_id, created_at);

SELECT ensure_month_partition('lobby_event', (now() + (offsets || ' month')::interval)::date)
FROM generate_series(0, 2) AS offsets;

-- +goose Down
DROP TABLE lobby_event;
DROP TABLE lobby_membership;
DROP TABLE lobby_pool;
DROP TABLE lobby;

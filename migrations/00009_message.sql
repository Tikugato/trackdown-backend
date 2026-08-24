-- +goose Up
CREATE TABLE message (
    id uuid NOT NULL,
    lobby_id uuid NOT NULL REFERENCES lobby (id),
    round_id uuid REFERENCES round (id),
    player_id uuid REFERENCES player (id),
    kind text NOT NULL CHECK (kind IN ('guess', 'chat', 'system')),
    body text NOT NULL,
    char_count smallint NOT NULL CHECK (char_count >= 0),
    correct boolean NOT NULL DEFAULT false,
    near_miss boolean NOT NULL DEFAULT false,
    from_autocomplete boolean NOT NULL DEFAULT false,
    elapsed_ms integer CHECK (elapsed_ms >= 0),
    sent_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, sent_at),
    CHECK ((kind = 'system') = (player_id IS NULL)),
    CHECK (kind = 'guess' OR NOT (correct OR near_miss OR from_autocomplete))
) PARTITION BY RANGE (sent_at);

CREATE INDEX message_lobby_idx ON message (lobby_id, sent_at);
CREATE INDEX message_round_idx ON message (round_id, sent_at) WHERE round_id IS NOT NULL;

SELECT ensure_month_partition('message', (now() + (offsets || ' month')::interval)::date)
FROM generate_series(0, 2) AS offsets;

-- +goose Down
DROP TABLE message;

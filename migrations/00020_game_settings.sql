-- +goose Up
ALTER TABLE game ADD COLUMN settings jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE game g SET settings = l.settings FROM lobby l WHERE l.id = g.lobby_id;

CREATE INDEX round_ended_at_idx ON round (ended_at) WHERE ended_at IS NOT NULL;

-- +goose Down
DROP INDEX round_ended_at_idx;
ALTER TABLE game DROP COLUMN settings;

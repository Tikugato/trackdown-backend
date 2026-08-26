-- +goose Up
ALTER TABLE round_result ADD COLUMN speed numeric NOT NULL DEFAULT 0 CHECK (speed >= 0);

-- +goose Down
ALTER TABLE round_result DROP COLUMN speed;

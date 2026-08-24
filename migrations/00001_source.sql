-- +goose Up
CREATE TABLE source (
    id uuid PRIMARY KEY,
    kind text NOT NULL UNIQUE,
    name text NOT NULL,
    is_active boolean NOT NULL DEFAULT true,
    last_full_reconcile_at timestamptz,
    last_incremental_at timestamptz
);

-- +goose Down
DROP TABLE source;

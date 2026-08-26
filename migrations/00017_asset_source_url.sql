-- +goose Up
CREATE UNIQUE INDEX asset_source_url_key ON asset (source_url) WHERE source_url IS NOT NULL;

-- +goose Down
DROP INDEX asset_source_url_key;

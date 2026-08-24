-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION ensure_month_partition(parent text, month date) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    period_start date := date_trunc('month', month)::date;
    period_end date := (date_trunc('month', month) + interval '1 month')::date;
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
        parent || '_' || to_char(period_start, 'YYYYMM'),
        parent,
        period_start,
        period_end
    );
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION ensure_month_partition(text, date);

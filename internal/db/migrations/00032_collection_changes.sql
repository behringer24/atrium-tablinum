-- +goose Up
-- A change count per collection: how many statements have changed its records so far. Two equal counts mean that
-- the records are the same, so whatever was computed from them is still right. The triggers of migration 00024 keep
-- it with the other counts, for every write, import, schema change, undo and delete: each statement that really
-- changed a record adds one (an update that keeps the size as well, which left no row before). Like the other
-- counts it is the row in collection_counts plus the rows in collection_count_changes, so it is exact in every
-- transaction, whatever the order in which writes commit.
ALTER TABLE collection_counts ADD COLUMN changes bigint NOT NULL DEFAULT 0;
ALTER TABLE collection_count_changes ADD COLUMN changes bigint NOT NULL DEFAULT 0;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION collection_objects_count_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    src text := CASE TG_OP
        WHEN 'INSERT' THEN 'SELECT collection_id, 1 AS sign, data, extra FROM new_rows'
        WHEN 'DELETE' THEN 'SELECT collection_id, -1 AS sign, data, extra FROM old_rows'
        ELSE 'SELECT x.* FROM new_rows n JOIN old_rows o ON o.id = n.id,
              LATERAL (VALUES (n.collection_id, 1, n.data, n.extra), (o.collection_id, -1, o.data, o.extra)) x(collection_id, sign, data, extra)
              WHERE n.data <> o.data OR n.extra <> o.extra OR n.collection_id <> o.collection_id'
    END;
BEGIN
    EXECUTE 'WITH rows AS MATERIALIZED (' || src || '), totals AS (
        SELECT collection_id, sum(sign) AS objects, sum(sign * (extra <> ''{}'')::int) AS with_extra,
               sum(sign * (octet_length(data::text) + octet_length(extra::text))) AS bytes
        FROM rows GROUP BY collection_id
    ), names AS (
        SELECT collection_id, name, sum(sign * in_data) AS in_data, sum(sign * in_extra) AS in_extra FROM (
            SELECT collection_id, sign, k AS name, 1 AS in_data, 0 AS in_extra FROM rows, jsonb_object_keys(data) k
            UNION ALL
            SELECT collection_id, sign, k, 0, 1 FROM rows, jsonb_object_keys(extra) k
        ) x GROUP BY collection_id, name
    ), fields AS (
        SELECT collection_id, jsonb_object_agg(name, jsonb_build_array(in_data, in_extra)) AS fields
        FROM names WHERE in_data <> 0 OR in_extra <> 0 GROUP BY collection_id
    )
    INSERT INTO collection_count_changes (collection_id, objects, with_extra, bytes, fields, changes)
    SELECT t.collection_id, t.objects, t.with_extra, t.bytes, COALESCE(f.fields, ''{}''), 1
    FROM totals t LEFT JOIN fields f USING (collection_id)
    WHERE EXISTS (SELECT 1 FROM collections c WHERE c.space_id = t.collection_id)';
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION collection_objects_count_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    src text := CASE TG_OP
        WHEN 'INSERT' THEN 'SELECT collection_id, 1 AS sign, data, extra FROM new_rows'
        WHEN 'DELETE' THEN 'SELECT collection_id, -1 AS sign, data, extra FROM old_rows'
        ELSE 'SELECT x.* FROM new_rows n JOIN old_rows o ON o.id = n.id,
              LATERAL (VALUES (n.collection_id, 1, n.data, n.extra), (o.collection_id, -1, o.data, o.extra)) x(collection_id, sign, data, extra)
              WHERE n.data <> o.data OR n.extra <> o.extra OR n.collection_id <> o.collection_id'
    END;
BEGIN
    EXECUTE 'WITH rows AS MATERIALIZED (' || src || '), totals AS (
        SELECT collection_id, sum(sign) AS objects, sum(sign * (extra <> ''{}'')::int) AS with_extra,
               sum(sign * (octet_length(data::text) + octet_length(extra::text))) AS bytes
        FROM rows GROUP BY collection_id
    ), names AS (
        SELECT collection_id, name, sum(sign * in_data) AS in_data, sum(sign * in_extra) AS in_extra FROM (
            SELECT collection_id, sign, k AS name, 1 AS in_data, 0 AS in_extra FROM rows, jsonb_object_keys(data) k
            UNION ALL
            SELECT collection_id, sign, k, 0, 1 FROM rows, jsonb_object_keys(extra) k
        ) x GROUP BY collection_id, name
    ), fields AS (
        SELECT collection_id, jsonb_object_agg(name, jsonb_build_array(in_data, in_extra)) AS fields
        FROM names WHERE in_data <> 0 OR in_extra <> 0 GROUP BY collection_id
    )
    INSERT INTO collection_count_changes (collection_id, objects, with_extra, bytes, fields)
    SELECT t.collection_id, t.objects, t.with_extra, t.bytes, COALESCE(f.fields, ''{}'')
    FROM totals t LEFT JOIN fields f USING (collection_id)
    WHERE (t.objects <> 0 OR t.with_extra <> 0 OR t.bytes <> 0 OR f.fields IS NOT NULL)
      AND EXISTS (SELECT 1 FROM collections c WHERE c.space_id = t.collection_id)';
    RETURN NULL;
END $$;
-- +goose StatementEnd
ALTER TABLE collection_count_changes DROP COLUMN changes;
ALTER TABLE collection_counts DROP COLUMN changes;

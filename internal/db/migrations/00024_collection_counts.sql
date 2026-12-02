-- +goose Up
-- Counts per collection, so that the limits of a space, describe_collection and the missing values that
-- every query reports need no pass over the records. Triggers on collection_objects keep them for every
-- write, import, schema change, undo and delete, whatever code runs it.
--
-- A statement does not change collection_counts itself: it adds a row of differences to
-- collection_count_changes. Writes to the same collection therefore never wait for each other because
-- of the counts. A write folds the differences into collection_counts before it commits, when no other
-- write is doing so (internal/collections/counts.go). The counts of a collection are its row in
-- collection_counts plus its rows in collection_count_changes.
--
-- objects counts the records, with_extra those that keep anything in extra, bytes the size of data and
-- extra as JSON text (the measure of the size limit of a record). fields maps every name found in data
-- or extra to [records with it in data, records with it in extra].

CREATE TABLE collection_counts (
    collection_id uuid   PRIMARY KEY REFERENCES collections(space_id) ON DELETE CASCADE,
    objects       bigint NOT NULL DEFAULT 0,
    with_extra    bigint NOT NULL DEFAULT 0,
    bytes         bigint NOT NULL DEFAULT 0,
    fields        jsonb  NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(fields) = 'object')
);

CREATE TABLE collection_count_changes (
    collection_id uuid   NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    objects       bigint NOT NULL,
    with_extra    bigint NOT NULL,
    bytes         bigint NOT NULL,
    fields        jsonb  NOT NULL CHECK (jsonb_typeof(fields) = 'object')
);

CREATE INDEX collection_count_changes_collection ON collection_count_changes (collection_id);

-- One function for the three triggers below. A trigger with transition tables handles one kind of
-- statement, and a query may only name the transition tables that statement has, so the rows are
-- chosen first and the sums are written once. An update counts only records whose values changed.
-- A delete that cascades from a removed collection records nothing.
-- +goose StatementBegin
CREATE FUNCTION collection_objects_count_changes() RETURNS trigger LANGUAGE plpgsql AS $$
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

CREATE TRIGGER collection_objects_count_insert AFTER INSERT ON collection_objects
    REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION collection_objects_count_changes();
CREATE TRIGGER collection_objects_count_update AFTER UPDATE ON collection_objects
    REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION collection_objects_count_changes();
CREATE TRIGGER collection_objects_count_delete AFTER DELETE ON collection_objects
    REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION collection_objects_count_changes();

-- The counts of the collections that exist already.
INSERT INTO collection_counts (collection_id, objects, with_extra, bytes, fields)
SELECT c.space_id,
       COALESCE(t.objects, 0), COALESCE(t.with_extra, 0), COALESCE(t.bytes, 0), COALESCE(f.fields, '{}')
FROM collections c
LEFT JOIN (
    SELECT collection_id, count(*) AS objects, count(*) FILTER (WHERE extra <> '{}') AS with_extra,
           sum(octet_length(data::text) + octet_length(extra::text)) AS bytes
    FROM collection_objects GROUP BY collection_id
) t ON t.collection_id = c.space_id
LEFT JOIN (
    SELECT collection_id, jsonb_object_agg(name, jsonb_build_array(in_data, in_extra)) AS fields FROM (
        SELECT collection_id, name, sum(in_data) AS in_data, sum(in_extra) AS in_extra FROM (
            SELECT collection_id, k AS name, 1 AS in_data, 0 AS in_extra FROM collection_objects, jsonb_object_keys(data) k
            UNION ALL
            SELECT collection_id, k, 0, 1 FROM collection_objects, jsonb_object_keys(extra) k
        ) x GROUP BY collection_id, name
    ) n GROUP BY collection_id
) f ON f.collection_id = c.space_id;

-- +goose Down
DROP TRIGGER collection_objects_count_delete ON collection_objects;
DROP TRIGGER collection_objects_count_update ON collection_objects;
DROP TRIGGER collection_objects_count_insert ON collection_objects;
DROP FUNCTION collection_objects_count_changes();
DROP TABLE collection_count_changes;
DROP TABLE collection_counts;

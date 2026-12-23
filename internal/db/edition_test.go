package db

import (
	"context"
	"testing"
	"testing/fstest"
)

// The migrations of an edition run after the core's, in their own sequence: their version 1 does not
// collide with the core's version 1, and a second start applies nothing again.
func TestMigrateEdition(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	if err := Migrate(ctx, pool, Embedding{Model: "test", Dimensions: 4}); err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"00001_first.sql": {Data: []byte("-- +goose Up\nCREATE TABLE edition_sample (id int PRIMARY KEY, user_id uuid REFERENCES users(id));\n" +
			"-- +goose Down\nDROP TABLE edition_sample;\n")},
		"00002_second.sql": {Data: []byte("-- +goose Up\nALTER TABLE edition_sample ADD COLUMN note text;\n" +
			"-- +goose Down\nALTER TABLE edition_sample DROP COLUMN note;\n")},
	}
	for i := 0; i < 2; i++ {
		if err := MigrateEdition(ctx, pool, fsys); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO edition_sample (id, note) VALUES (1, 'x')`); err != nil {
		t.Fatalf("the edition's table: %v", err)
	}
	var edition, core int
	if err := pool.QueryRow(ctx, `SELECT max(version_id) FROM edition_goose_db_version`).Scan(&edition); err != nil || edition != 2 {
		t.Errorf("edition version %d %v", edition, err)
	}
	if err := pool.QueryRow(ctx, `SELECT max(version_id) FROM goose_db_version`).Scan(&core); err != nil || core < 30 {
		t.Errorf("core version %d %v", core, err)
	}
	// Without an edition's migrations nothing happens.
	if err := MigrateEdition(ctx, pool, nil); err != nil {
		t.Fatal(err)
	}
}

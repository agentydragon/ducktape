package recordstore

import "testing"

func TestInventoryRejectsUnreviewedTable(t *testing.T) {
	db := openMigrated(t).db
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := inventory(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE unexpected (id bigint)"); err != nil {
		t.Fatal(err)
	}
	if err := inventory(ctx, tx); err == nil {
		t.Fatal("partial inventory accepted")
	}
}

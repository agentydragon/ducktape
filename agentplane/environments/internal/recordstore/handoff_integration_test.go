package recordstore

import "testing"

func TestHandoff(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{"publish", "resume", "abort"} {
		t.Run(mode, func(t *testing.T) {
			src := openMigrated(t).db
			raw, dst := prepareSessions(t)
			mustExec(t, src, "INSERT INTO environment_template VALUES ('first',gen_random_uuid(),'{}')")
			old, err := src.PrepareContext(ctx, "DELETE FROM environment_template")
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			if mode != "publish" {
				// Simulate losing the process between commits.
				var id string
				if err := dst.QueryRowContext(ctx, "SELECT obj_description('environment_import'::regnamespace,'pg_namespace')").Scan(&id); err != nil {
					t.Fatal(err)
				}
				tx, err := src.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if err := freeze(ctx, tx, id); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				_, wrong := prepareSessions(t)
				if Abort(ctx, src, wrong) == nil || Cutover(ctx, src, wrong) == nil {
					t.Fatal("accepted wrong target")
				}
			}
			if mode == "abort" {
				if err := Abort(ctx, src, dst); err != nil {
					t.Fatal(err)
				}
				mustExec(t, src, "DELETE FROM environment_template")
				if Prepare(ctx, raw) == nil {
					t.Fatal("reused aborted import")
				}
				return
			}
			if err := Cutover(ctx, src, dst); err != nil {
				t.Fatal(err)
			}
			if _, err := old.ExecContext(ctx); err == nil {
				t.Fatal("stale writer succeeded")
			}
			if Abort(ctx, src, dst) == nil || Copy(ctx, src, dst) == nil {
				t.Fatal("modified published store")
			}
			var name string
			if err := dst.QueryRowContext(ctx, "SELECT name FROM environment_records.environment_template").Scan(&name); err != nil || name != "first" {
				t.Fatalf("published template %q: %v", name, err)
			}
		})
	}
}

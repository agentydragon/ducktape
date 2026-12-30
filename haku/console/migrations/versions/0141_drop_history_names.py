"""Drop an unused trigger function and take the `haku_0009_` prefix off the trigger and function names."""

from alembic import op

revision: str = "0141"
down_revision: str | None = "0140"
branch_labels: str | None = None
depends_on: str | None = None


def upgrade() -> None:
    op.execute("DROP FUNCTION prevent_conversation_identity_update()")
    # A constraint trigger is also a `pg_constraint` row, which is renamed separately.
    op.execute(r"""
        DO $$
        DECLARE
            f record;
            t record;
        BEGIN
            FOR f IN
                SELECT oid::regprocedure AS signature, proname FROM pg_proc
                WHERE pronamespace = current_schema()::regnamespace AND proname LIKE 'haku\_0009\_%'
            LOOP
                EXECUTE format('ALTER FUNCTION %s RENAME TO %I', f.signature, replace(f.proname, 'haku_0009_', ''));
            END LOOP;
            -- Bodies call each other by name.
            FOR f IN
                SELECT oid FROM pg_proc
                WHERE pronamespace = current_schema()::regnamespace AND prosrc LIKE '%haku\_0009\_%'
            LOOP
                EXECUTE replace(pg_get_functiondef(f.oid), 'haku_0009_', '');
            END LOOP;
            FOR t IN
                SELECT tgname, tgrelid::regclass AS relation, tgconstraint FROM pg_trigger
                WHERE NOT tgisinternal AND tgname LIKE '%trg\_haku\_0009\_%'
            LOOP
                EXECUTE format(
                    'ALTER TRIGGER %I ON %s RENAME TO %I', t.tgname, t.relation, replace(t.tgname, 'haku_0009_', '')
                );
                IF t.tgconstraint <> 0 THEN
                    EXECUTE format(
                        'ALTER TABLE %s RENAME CONSTRAINT %I TO %I',
                        t.relation, t.tgname, replace(t.tgname, 'haku_0009_', '')
                    );
                END IF;
            END LOOP;
        END
        $$
    """)


def downgrade() -> None:
    raise RuntimeError("0141 is forward-only")

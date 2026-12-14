"""PG 18 restricts `search_path` during CREATE MATERIALIZED VIEW.

This module verifies the function-level workaround used by the migration.
"""

import pytest
import pytest_bazel
from sqlalchemy import Engine, text

# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = ["testing.postgres_fixtures"]


def test_pg18_unqualified_table_in_function_fails_in_matview(empty_postgres_engine: Engine) -> None:
    """PG 18 restricts search_path to 'pg_catalog, pg_temp' during matview creation.

    This causes SQL function inlining to fail when the function body uses
    unqualified table references. Commit 4b74ebf726 made CREATE MATERIALIZED
    VIEW use the REFRESH code path, which calls RestrictSearchPath().
    """
    with empty_postgres_engine.begin() as conn:
        conn.execute(text("CREATE TABLE items (id int PRIMARY KEY, val text)"))
        conn.execute(
            text("""
            CREATE FUNCTION get_val(p_id int) RETURNS text
            LANGUAGE sql STABLE AS $$
                SELECT val FROM items WHERE id = p_id
            $$
        """)
        )
        with pytest.raises(Exception, match="does not exist"):
            conn.execute(text("CREATE MATERIALIZED VIEW mv AS SELECT get_val(1) AS result"))


def test_set_search_path_fixes_matview_creation(empty_postgres_engine: Engine) -> None:
    """SET search_path on the function prevents inlining, avoiding the error."""
    with empty_postgres_engine.begin() as conn:
        conn.execute(text("CREATE TABLE items (id int PRIMARY KEY, val text)"))
        conn.execute(
            text("""
            CREATE FUNCTION get_val_sp(p_id int) RETURNS text
            LANGUAGE sql STABLE
            SET search_path = public
            AS $$
                SELECT val FROM items WHERE id = p_id
            $$
        """)
        )
        conn.execute(text("CREATE MATERIALIZED VIEW mv AS SELECT get_val_sp(1) AS result"))


if __name__ == "__main__":
    pytest_bazel.main()

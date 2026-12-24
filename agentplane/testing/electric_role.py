"""The `electric` role History's baseline migration grants, which every History test database needs."""

from sqlalchemy import create_engine, text

# The URL uses the psycopg dialect, which SQLAlchemy loads at runtime.
# gazelle:include_dep @pypi//psycopg

_CREATE_ELECTRIC_ROLE = text(
    "DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'electric') "
    "THEN CREATE ROLE electric; END IF; END $$"
)


def ensure_electric_role(admin_url: str) -> None:
    """Create the cluster-wide role before migrations, as the deployment's database does."""
    engine = create_engine(admin_url, isolation_level="AUTOCOMMIT")
    try:
        with engine.connect() as connection:
            connection.execute(_CREATE_ELECTRIC_ROLE)
    finally:
        engine.dispose()

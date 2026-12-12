"""PostgreSQL URLs for Go services running against test containers."""

from util.db_url import render_postgresql_url


def go_postgres_url(url: str) -> str:
    """Replace the SQLAlchemy driver and query with the local container's non-TLS connection settings."""
    return render_postgresql_url(url, "postgresql", query={"sslmode": "disable"})

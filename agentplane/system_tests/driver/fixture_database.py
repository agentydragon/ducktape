"""SQL against the fixture's disposable PostgreSQL, for state the services' RPCs do not expose."""

POSTGRES_NAME = "postgres"
POSTGRES = f"deployment/{POSTGRES_NAME}"
POSTGRES_USER = "fixture_admin"


def psql_command(database: str, statement: str | None = None) -> tuple[str, ...]:
    """kubectl arguments for the fixture namespace. Omit the statement to read SQL from stdin."""
    target = (
        POSTGRES,
        "--",
        "psql",
        "--host=/tmp",
        f"--username={POSTGRES_USER}",
        f"--dbname={database}",
        "--no-psqlrc",
        "--tuples-only",
        "--no-align",
        "--set=ON_ERROR_STOP=1",
    )
    if statement is None:
        return ("exec", "--stdin", *target)
    return ("exec", *target, "--command", statement)

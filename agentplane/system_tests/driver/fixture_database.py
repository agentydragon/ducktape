"""SQL against the fixture's disposable PostgreSQL, for state the services' RPCs do not expose."""

POSTGRES = "deployment/postgres"


def psql_command(database: str, statement: str | None = None) -> tuple[str, ...]:
    """kubectl arguments for the fixture namespace. Omit the statement to read SQL from stdin."""
    target = (
        POSTGRES,
        "--",
        "psql",
        "--host=/tmp",
        "--username=fixture_admin",
        f"--dbname={database}",
        "--no-psqlrc",
        "--tuples-only",
        "--no-align",
        "--set=ON_ERROR_STOP=1",
    )
    if statement is None:
        return ("exec", "--stdin", *target)
    return ("exec", *target, "--command", statement)

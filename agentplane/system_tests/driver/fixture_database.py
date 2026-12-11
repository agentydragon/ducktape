"""SQL against the fixture's disposable PostgreSQL, for state the services' RPCs do not expose."""

from agentplane.system_tests.driver.cluster import Cluster

# The fixture's PostgreSQL Deployment, in the fixture namespace.
POSTGRES = "deployment/postgres"


def psql(database: str, statement: str) -> tuple[str, ...]:
    """The command that runs statement in database inside the PostgreSQL Pod and prints bare tuples."""
    return (
        "psql",
        "--host=/tmp",
        "--username=fixture_admin",
        f"--dbname={database}",
        "--no-psqlrc",
        "--tuples-only",
        "--no-align",
        "--set=ON_ERROR_STOP=1",
        "--command",
        statement,
    )


async def fixture_sql(cluster: Cluster, database: str, statement: str) -> str:
    return await cluster.exec(POSTGRES, *psql(database, statement))

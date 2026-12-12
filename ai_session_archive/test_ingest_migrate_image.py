"""The importer image carries and can apply its own Alembic history."""

# gazelle:include_dep //testing:postgres_fixtures
import pytest_bazel
from sqlalchemy import Engine, text
from testcontainers.community.postgres import PostgresContainer

from ai_session_archive import ingest_test_image
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer

pytest_plugins = ["testing.postgres_fixtures"]


def test_importer_image_runs_migrations(empty_postgres_engine: Engine, postgres_container: PostgresContainer) -> None:
    # Sharing Postgres's network namespace gives the image the same address
    # as a CNPG service without relying on the test runner's mapped host port.
    container_url = empty_postgres_engine.url.set(host="127.0.0.1", port=postgres_container.port).render_as_string(
        hide_password=False
    )
    with LoggedContainer(
        load_oci_image(ingest_test_image.LAYOUT_RLOCATION),
        test_name="archive-importer-migration",
        network_mode=f"container:{postgres_container.get_wrapped_container().id}",
        command=["--migrate-database"],
    ).with_env("DATABASE_URL", container_url) as container:
        assert container.get_wrapped_container().wait(timeout=30)["StatusCode"] == 0

    with empty_postgres_engine.connect() as connection:
        assert connection.scalar(text("SELECT to_regclass('public.sessions')")) is not None
        assert connection.scalar(text("SELECT version_num FROM alembic_version_ai_session_archive"))


if __name__ == "__main__":
    pytest_bazel.main()

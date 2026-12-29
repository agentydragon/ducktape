"""Render the native Pod stack for trust, Egress, and CLI route checks."""

import argparse
from pathlib import Path

from agentplane.system_tests.deployment import suite_deployment
from agentplane.system_tests.deployment.render_fixture import write_fixture
from agentplane.system_tests.deployment.rendered_fixture import MODEL_PLACEHOLDERS, Backend, EnvironmentRuntime


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    fixture = suite_deployment.render(
        runtime=EnvironmentRuntime.POD,
        backend=Backend.LOCAL_MODEL,
        include_app=False,
        include_history=False,
        include_observer=False,
    )
    write_fixture(args.output, fixture, models=MODEL_PLACEHOLDERS[Backend.LOCAL_MODEL])


if __name__ == "__main__":
    main()

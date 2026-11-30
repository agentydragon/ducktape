"""Register the PostgreSQL and Policy Controller fixtures for the Notification process fixture test."""

from agentplane.policy_controller.testing.fixtures import policy_controllers
from testing.postgres_fixtures import database_names, postgres_admin_url, postgres_container, postgres_image

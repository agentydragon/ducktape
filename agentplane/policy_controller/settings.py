"""Policy Controller settings inputs besides the file config.proto describes."""

from enum import StrEnum

CONFIG_FILE_ENV = "AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE"
# Runtime Secret input: the URL of the Policy Controller's own PostgreSQL database.
DATABASE_URL_ENV = "AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL"


class ClaimOwnerKind(StrEnum):
    """The values of config.proto's `claim_owners`."""

    SANDBOX = "sandbox"
    SESSION = "session"
    CONNECTION = "connection"

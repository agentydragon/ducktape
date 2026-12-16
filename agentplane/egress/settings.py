"""Environment inputs of the Go egress proxy; its settings file's schema is `config.proto`."""

# Names the required settings file.
CONFIG_FILE_ENV = "AGENTPLANE_EGRESS_CONFIG_FILE"
# The history database URL, from a Secret; never in the settings file.
DATABASE_URL_ENV = "AGENTPLANE_EGRESS_DATABASE_URL"

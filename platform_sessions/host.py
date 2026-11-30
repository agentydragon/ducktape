"""Shared errors for platform session providers."""


class IntegrationError(Exception):
    """A sanitized outcome that an integration wants to show its owner."""

    def __init__(self, code: str, status: int):
        super().__init__(code)
        self.code = code
        self.status = status

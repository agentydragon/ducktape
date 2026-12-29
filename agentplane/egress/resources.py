"""Derive the placeholder for a credential definition by name."""

PLACEHOLDER_PREFIX = "agentplane-credential-"


def placeholder_of(credential_name: str) -> str:
    """What an Environment sends where the credential goes. Derived and never authored, so one placeholder
    means one credential without anything having to check that two spellings agree; the separator is
    `-` and not `:` because a `:` cannot be a `basicUsername` component, which ends at the first one.
    """
    return f"{PLACEHOLDER_PREFIX}{credential_name}"

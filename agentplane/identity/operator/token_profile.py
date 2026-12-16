"""Operator access-token contracts, as `operator_oidc.token_profile` and `login_token_profile` name them."""

from enum import StrEnum


class TokenProfile(StrEnum):
    AUTHENTIK = "authentik"
    DEX = "dex"

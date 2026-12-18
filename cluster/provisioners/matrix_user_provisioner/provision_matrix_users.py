"""Provision the Matrix admin on Synapse.

Idempotent. Requires REGISTRATION_SECRET and ADMIN_PASSWORD.
"""

import hashlib
import hmac
import logging
import os

import httpx

logger = logging.getLogger(__name__)

SYNAPSE_URL = "http://matrix-synapse.matrix.svc.cluster.local:8008"
ADMIN_USERNAME = "provisioner"
SERVER_NAME = "allegedly.works"


def register_admin(client: httpx.Client, registration_secret: str, admin_password: str) -> None:
    """Register the provisioner admin via the shared secret."""
    register_url = f"{SYNAPSE_URL}/_synapse/admin/v1/register"
    nonce = client.get(register_url).json()["nonce"]

    # HMAC-SHA1: nonce\0username\0password\0admin
    mac_input = f"{nonce}\0{ADMIN_USERNAME}\0{admin_password}\0admin"
    mac = hmac.new(registration_secret.encode(), mac_input.encode(), hashlib.sha1).hexdigest()

    resp = client.post(
        register_url,
        json={"nonce": nonce, "username": ADMIN_USERNAME, "password": admin_password, "admin": True, "mac": mac},
    )
    if resp.status_code == 400 and resp.json().get("errcode") == "M_USER_IN_USE":
        logger.info("Admin @%s:%s already exists, skipping", ADMIN_USERNAME, SERVER_NAME)
        return
    resp.raise_for_status()
    logger.info("Registered admin @%s", resp.json()["user_id"])


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(message)s")
    registration_secret = os.environ["REGISTRATION_SECRET"]
    admin_password = os.environ["ADMIN_PASSWORD"]
    with httpx.Client(timeout=30) as client:
        register_admin(client, registration_secret, admin_password)


if __name__ == "__main__":
    main()

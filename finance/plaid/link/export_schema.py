"""Print the Link API schema without starting the sync worker."""

import json

from finance.plaid.db.config import PlaidWebSettings
from finance.plaid.link.app import create_app


def main() -> None:
    settings = PlaidWebSettings(
        plaid_env="sandbox",
        client_id="schema",
        client_secret="schema",
        DATABASE_URL="postgresql://example.invalid/plaid",
        public_base_url="https://link.example.test",
        webhook_url="https://link.example.test/webhooks/plaid",
        target_namespace="plaid-mcp",
        oidc_issuer="https://idp.example.test",
        oidc_client_id="schema",
        oidc_client_secret="schema",
        oidc_session_secret="schema",
    )
    print(json.dumps(create_app(settings).openapi(), indent=2))


if __name__ == "__main__":
    main()

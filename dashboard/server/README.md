# Dashboard server

`//dashboard/server:api_image` serves [Dashboard](https://dashboard.allegedly.works),
including Overview at `/`, AI quota at `/aiquota`, and Plaid Spend at `/spending`.
The browser shell is built by `//dashboard/frontend:bundle`. It holds one subscription
per section across page navigation. Each stream sends separate `view` and `health`
events. A source outage can leave the HTTP stream open and the previous view visible.

The confidential Authentik `dashboard-web` client signs in through `/auth/login`
and `/auth/callback`. The server issues a host-only, HTTP-only session cookie
for browser pages, assets, and data requests. Authentik application policies
control who can sign in. `/auth/logout` accepts a same-origin POST.
`/api/session` checks the browser cookie alone. Clients use it to distinguish an
expired session from a failed connection. A signed-out visit to a dashboard page
serves a static sign-in page without dashboard data or assets. The page saves the
relative destination in tab-local storage before starting login. After login, the
app checks the origin and route before restoring the destination, including the
selected spending page and its query string. The former `/quotas` URL and spending
tab fragments are normalized to current paths after login. Browsers without
session storage open Overview instead.

The public Authentik `dashboard-desktop` client uses Authorization Code with
PKCE. The API pins issuer and signing keys and verifies the access token's
expiry, audience, and authorized party. Desktop access tokens and signed
browser sessions can read both domains.

| Credential                      | Quota routes under `/api/quota` | Spend routes under `/api/spend`              |
| ------------------------------- | ------------------------------- | -------------------------------------------- |
| Browser session                 | All                             | All                                          |
| Desktop OIDC access token       | All                             | All                                          |
| `AIQUOTA_API_BEARER_TOKEN`      | All                             | None                                         |
| `PLAID_SPEND_VIEW_BEARER_TOKEN` | None                            | `/v2/view`, `/v2/events`, `/v1/pace-history` |

Spending machine access requires a separately configured opaque secret. Keep
it unset for quota-only deployments and agent access. The two machine secrets
must differ. A request with an explicit Authorization header is authorized
using that credential, even if it also has a cookie.

The [AI quota endpoints](../aiquota/README.md#endpoints) and [spend endpoints](../../finance/plaid/spend/README.md#api)
retain independent polling and notification streams. Configuration is loaded at
process startup. Postgres read connections open lazily, the spend listener
reconnects independently, and ClickHouse schema preparation retries on writes.

- `/healthz` and `/readyz` check the shared process for Kubernetes.
- `/readyz/quota` reports collector and ClickHouse persistence readiness.
- `/readyz/spend` reports the Postgres notification listener's readiness.
- `/metrics` exposes quota collection counters and gauges to Alloy.

The diagnostics report backend state independently of pod readiness so either
HTTP API can serve while the other's backend reconnects.

# Backend database identity

[`props/backend/auth.py`](../backend/auth.py) resolves machine credentials and
browser sessions. Routes choose `CallerDb` or `AdminDb` separately from their
HTTP authorization policy.

## CallerDb

Machine callers authenticate with base64-encoded Postgres credentials in a
`Basic` or `Bearer` header. Agent requests connect as their `agent_{run_id}` role;
PostgreSQL RLS filters the rows visible to that run. Evaluators use their
read-only Postgres role. These connections are per request and use `NullPool`.

`CallerDb` is used by read routes for definitions, runs, statistics and ground
truth. The route and its RLS policies define the exact access; see
[`ground_truth.py`](../backend/routes/ground_truth.py) and
[`runs.py`](../backend/routes/runs.py).

## AdminDb

`AdminDb` is the backend's shared privileged database connection. Run creation
uses it after route-level authorization; it is not itself an authorization check.
The `/api/runs/validation`, `/api/runs/optimize` and `/api/runs/improve` routes
require an admin or evaluator. `/api/runs/critic` also accepts a critic-dev agent
credential so it can start child critics.

## Browser authentication

When `PROPS_OIDC_ISSUER` is configured, browser users sign in through Authentik.
Only allowlisted SSO users get admin access, through the shared `AdminDb`. Without
OIDC, the browser sends a Bearer token containing base64-encoded Postgres
credentials. In dev mode, the backend logs an admin URL with its database token.
Localhost alone grants no access.
See [`oidc.py`](../backend/oidc.py) and
[`auth_routes.py`](../backend/routes/auth_routes.py).

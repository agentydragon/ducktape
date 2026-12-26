# Grocy alternatives, April 2026

Keep [Grocy with the MCP adapter](../README.md). No surveyed option combined
stock transfers, expiry, shopping lists and barcodes with native OIDC and a
reliable API. Grocy needs an Authentik outpost, client-side batching and
[OpenAPI corrections](../fix_openapi_spec.py).

- **Pantry (netz-sg)** came closest on inventory, expiry, recipes and lists.
  Early single-user Next.js/SQLite project with JWT, no OIDC, MCP or OpenAPI spec.
- **KitchenOwl** offered OIDC, mobile apps, a community Helm chart and shopping
  lists but lacked stock and expiry tracking and API docs.
- **Mealie** covered recipes and meal planning with group-based OIDC and a
  documented API. No inventory.
- **HomeBox** could track durable goods. Go, OIDC, Swagger, Helm and read-only
  `jeeves5454/Homebox-mcp`. No consumable stock, expiry or shopping lists.

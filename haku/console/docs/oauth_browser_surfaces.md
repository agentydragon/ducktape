# OAuth browser surfaces

The Console's only OAuth flow is Operator login; it issues no Agent credentials. Agent and OAuth
credential records are durable history; Operators can inspect Agents and change eligible access
profiles in Settings.

| Surface                 | Owner           | Reason                                                                                            |
| ----------------------- | --------------- | ------------------------------------------------------------------------------------------------- |
| Operator-login failure  | Console backend | A working authenticated Operator session cannot be assumed when establishing that session failed. |
| Authentik login/consent | Authentik theme | Authentik owns these documents; Haku templates cannot render them.                                |

Operator-login failure remains a small backend-rendered exception because the Operator session it
would use has failed to establish. Authentik documents remain owned by that service; align its
separately owned theme where practical, but do not attempt to imitate third-party consent documents.

# Props Dashboard Backend

FastAPI backend for the props evaluation dashboard. API at `http://localhost:8000`.

## Quick Start

For the local stack and frontend/backend dev server, see [Props setup](../README.md#setup).

## API

See <../docs/backend_api.md> for backend endpoint and agent-workflow details.

## Development

```bash
bbr build //props/frontend:bundle    # Regenerate API types after schema changes
```

Imports from `props.core` (agent types), `props.orchestration` (agent registry), `props.db` (ORM, config).
Frontend in `../frontend/`.

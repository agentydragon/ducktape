# Subscriptions

The subscription contract between the [Session Dispatcher](../controlplane/session_dispatcher/README.md), which owns
subscriptions and Session mailboxes, and the providers that watch sources and deliver events:
[GitHub Observer](../github_observer/README.md), the Action Service, the Thread Service and the Dispatcher itself for Session status.

- [`api/notifications.proto`](api/notifications.proto): `Source` and `Subscription` messages. Its package stays
  `agentplane.notification_service` because the name is on the wire.
- `model/`, `sourcecodec/`: Go subscription models and the `Source` codec.
- `github/model/`: the GitHub source schema.
- `notificationprovider/`: the provider side of the Dispatcher subscription protocol.
- [`docs/api.md`](docs/api.md): the API reference. [`docs/agents/`](docs/agents/index.md) holds the agent guides, served
  under `/notifications/`.

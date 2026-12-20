# Moving Environment records to Sessions

Freeze schema changes throughout the move. The inventory check requires Goose 17
and accounts for all Environment tables: templates and reservations (including
binary keys), Sandbox JSON, revisions and Identity pins, typed Runtime assignments,
volume allocations and Kubernetes claim pins. The data sequence is
`sandbox_record_version`; copy both last_value and is_called. Each Goose ledger
keeps its own local sequence and history. No user triggers remain at 17.

Sessions bootstraps its own public schema first. Its v42 baseline refuses a
nonempty schema. Use a separate schema for Environment tables. The deployed
migration locks (0x454E5653 and 0x44535043) and ledgers
(environments_goose_version and runner_gateway_dispatcher_goose_version)
are distinct. LISTEN channels are database-wide: sandbox_record_changes and
environment_template_changes do not overlap agentplane_dispatcher_dispatch,
agentplane_dispatcher_session, agentplane_dispatcher_mailbox or
agentplane_dispatcher_provider. Notifications are hints, not change capture.

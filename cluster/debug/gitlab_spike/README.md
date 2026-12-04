# GitLab replacement spike

Start with the [live rollout and paired comparisons](2026-10-25-live.md). The record covers a disposable GitLab deployment. Current migration decisions and cutover criteria are in the [Forgejo-to-GitLab plan](../../docs/plans/forgejo_to_gitlab_migration.md).

- [Component memory](2026-10-25-memory.md), [Sidekiq tuning](2026-10-25-sidekiq-startup.md), and [startup I/O](2026-10-26-startup-io.md) cover different measurements of the same deployment.
- [The 2026-11-30 Sidekiq restart diagnosis](2026-11-30-sidekiq-restart-startup.md) records the probe failure, startup timeline, and current CPU/I/O interpretation.
- The [migration preflight](2026-11-03-migration-preflight.md) and [source inventory](2026-11-04-source-inventory.md) are dated snapshots.
- The [retained results](results/) contain live acceptance, benchmark, and primary-isolation artifacts.

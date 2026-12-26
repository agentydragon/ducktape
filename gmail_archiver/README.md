# Gmail archiver

`gmail-archiver` uses an [authorized-user OAuth token](../gmail_api/README.md)
at `~/.gmail-mcp/token.json` or `--token-file`.

## Preview and apply

- `autoclean-inbox` previews by default. `--no-dry-run` archives eligible
  mail under `gmail-archiver/inbox-auto-cleaned` or a planner-specific label.
  [Registration](main.py) · [Queries and date rules](planners/)
- Filter and label changes prompt by default. `--dry-run` previews,
  `--no-dry-run` applies immediately. [Sync](cli/filters.py) deletes unmatched
  filters **before** creating replacements and continues after individual
  failures. Check `diff` again after sync. Use `upload` to create only.
- [Label pruning](cli/labels.py) protects system labels and both add and
  remove actions in filters. [Deletion](https://developers.google.com/workspace/gmail/api/reference/rest/v1/users.labels/delete)
  removes a label from every message and thread, including labeled mail
  outside the inbox.

```sh
gmail-archiver filters download -o current.yaml
gmail-archiver filters diff filters.yaml
gmail-archiver filters upload filters.yaml --dry-run
gmail-archiver filters sync filters.yaml --dry-run
gmail-archiver filters list
gmail-archiver filters apply FILTER_ID --query 'in:inbox' --dry-run
gmail-archiver labels list
gmail-archiver labels prune --dry-run
```

[Filter YAML](gmail_yaml_filters_models.py) follows
[gmail-yaml-filters](https://github.com/mesozoic/gmail-yaml-filters).
Export preserves `has_attachment`, `exclude_chats`, `size_bytes` and
`size_comparison`. Keep legacy search operator `size` separate.
[Replay](filter_planner.py) rejects unverified mappings including
`has_attachment: false`, explicit `exclude_chats` and unpaired size fields.

## TODO

- Strip PDFs and anonymize test mail.
- Add GitHub Sponsors and Stripe parsers.

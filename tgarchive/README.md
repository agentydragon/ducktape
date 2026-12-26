# Selective Telegram export

Run from the repository root in direnv with SOPS access to
[Telegram API credentials](../secrets/shared/telegram-api.yaml).

```sh
bb run //tgarchive:tg_backup_bin -- \
  --session "$PWD/tgarchive/session" --output "$PWD/tgarchive/backup" \
  "Some Group" @someuser
```

[Bazel](BUILD.bazel) supplies Telethon, PyYAML, tqdm and the encrypted
credential path. First login needs phone, code and any configured 2FA.
The explicit paths keep the login session (`session.session`) and private
exports under [ignored paths](../.gitignore) across runs. Keep both private.
Use a fresh `backup/<snapshot>` for each version you want to retain.

## Coverage and retries

- [Exporter](tg_backup.py) tries direct lookup (username, ID, `t.me/…`),
  then a unique exact dialog title. Separate output roots for chats that
  map to the same slug. Startup aborts a dangling Takeout on that session.
  On rate limit, wait the reported seconds.
- Each `<slug>/` gets fresh `entity.json` and `messages.json`. Exports
  visible history, excluding deleted messages, previous edits, secret chats
  and profile photos. Link previews retain URL and text only.
- Photos and documents download concurrently under `media/`. Resolve
  filenames via `_media_file`. The exporter writes the message list before
  waiting for downloads, so JSON alone cannot prove completion. Slow transfers
  log progress every 15 s. Reruns skip exact known sizes and retry truncated
  or unknown-size files. [Retry cases](test_tg_backup.py).

For searchable-by-date static HTML, see [tg-archive](https://github.com/knadh/tg-archive)
(SQLite, incremental sync, threaded replies and feeds). For a one-off JSON
query, [tg.sh](tg.sh) passes the API ID and hash to Telethon CLI in process
arguments. Telegram Desktop offers [account export](https://core.telegram.org/api/takeout).

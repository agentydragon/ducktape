# Release archiving

Preserve upstream GitHub release assets through deletion. Test recovery of
a removed release and of two tags with identically named assets.

- **Files only.** Schedule `gh release download` into separate directories
  per repository and tag, locally or with a subsequent S3/Garage upload.
  Decide which tags and asset patterns to retain.
- **Metadata.** Evaluate `github-backup` for descriptions and related
  issues, PRs, wikis and comments.
- **Web UI.** Before relying on Gitea/Forgejo pull mirroring, verify that
  it copies release records and attached files and retains them after
  upstream deletion. Git branches and tags alone cannot meet this goal.

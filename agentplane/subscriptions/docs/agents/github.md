# Follow GitHub activity

## PRs you open or take over

Subscribe immediately in the Session responsible for follow-up. Do this for each PR,
including drafts and individual stack entries. Use the **base repository** and PR number:

```bash
agentplane notifications subscribe github pr OWNER/REPO#NUMBER --checks --feedback --conflicts --lifecycle
```

Subscribe in the Session that owns follow-up, using the base repository and PR number. Confirm the
watch and then read the existing checks, comments, and reviews. On a notice, recheck the current head
and relevant GitHub state before acting. Cancel the watch when ownership or the work ends. For
branch, commit, or issue selectors and differences between webhook delivery and recovered
observations, see [/notifications/github_reference.md](/notifications/github_reference.md).

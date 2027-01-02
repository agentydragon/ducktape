# Follow GitHub activity

## PRs you open or take over

Subscribe immediately in the Session responsible for follow-up. Do this for each PR,
including drafts and individual stack entries. Use the **base repository** and PR number:

Save this request as `pr-watch.json`, filling in your inbox Session ID, repository, PR number
and a stable key for this watch. This example follows checks, feedback, conflicts and lifecycle:

```json
{
  "sessionId": "YOUR_SESSION_ID",
  "idempotencyKey": "review-owner-repo-123",
  "source": {
    "github": {
      "repository": "owner/repo",
      "subject": { "pullRequest": { "number": 123 } },
      "events": [
        { "event": "GITHUB_EVENT_NAME_CHECK_RUN" },
        { "event": "GITHUB_EVENT_NAME_STATUS" },
        { "event": "GITHUB_EVENT_NAME_ISSUE_COMMENT" },
        { "event": "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW" },
        { "event": "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT" },
        { "event": "GITHUB_EVENT_NAME_MERGEABILITY_CHANGED" },
        { "event": "GITHUB_EVENT_NAME_PULL_REQUEST" }
      ]
    }
  }
}
```

```bash
agentplane rpc sessions CreateSubscription @pr-watch.json
agentplane rpc sessions GetSubscription '{"sessionId":"YOUR_SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"}'
```

Check `.subscription.cancelled` and verify acceptance with the second call. Then read the current checks
and existing PR feedback on GitHub. Earlier comments are not replayed. Read conversation comments with
`GET /repos/OWNER/REPO/issues/NUMBER/comments?per_page=100`, inline review comments with
`GET /repos/OWNER/REPO/pulls/NUMBER/comments?per_page=100`, and submitted reviews with
`GET /repos/OWNER/REPO/pulls/NUMBER/reviews?per_page=100`, using the base repository and PR number.
For each endpoint, read every page by following `rel="next"` in the `Link` response header until
there is no next link.

For a narrower watch, use just the matching `source.github.events` entries:

| Interest  | ProtoJSON event entries                                                                                                                                     |
| --------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Checks    | `[{"event":"GITHUB_EVENT_NAME_CHECK_RUN"},{"event":"GITHUB_EVENT_NAME_STATUS"}]`                                                                            |
| Feedback  | `[{"event":"GITHUB_EVENT_NAME_ISSUE_COMMENT"},{"event":"GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW"},{"event":"GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT"}]` |
| Conflicts | `[{"event":"GITHUB_EVENT_NAME_MERGEABILITY_CHANGED"}]`                                                                                                      |
| Lifecycle | `[{"event":"GITHUB_EVENT_NAME_PULL_REQUEST"}]`                                                                                                              |

Combine the entries for multiple interests, or omit `events` for server defaults. Use a new key for a
different watch or to replace a cancelled watch.

From a Session without a shell, call the same RPC directly as your Identity. Code Mode tool
arguments use snake_case for the same request fields:

```js
await tools.sessions__CreateSubscription({
  arguments: {
    session_id: "YOUR_SESSION_ID",
    idempotency_key: "review-owner-repo-123",
    source: {
      github: {
        repository: "owner/repo",
        subject: { pull_request: { number: 123 } },
        events: [
          { event: "GITHUB_EVENT_NAME_CHECK_RUN" },
          { event: "GITHUB_EVENT_NAME_STATUS" },
          { event: "GITHUB_EVENT_NAME_ISSUE_COMMENT" },
          { event: "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW" },
          { event: "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT" },
          { event: "GITHUB_EVENT_NAME_MERGEABILITY_CHANGED" },
          { event: "GITHUB_EVENT_NAME_PULL_REQUEST" },
        ],
      },
    },
  },
});
```

Verify with `await tools.sessions__GetSubscription({arguments: {session_id: "YOUR_SESSION_ID", subscription_id: "SUBSCRIPTION_ID"}})`.
Then read the current checks and existing PR feedback as above. On a notice, recheck the current head
and relevant GitHub state before acting. Cancel the watch when ownership or the work ends.
For other selectors and what the service can recover, see [/notifications/github_reference.md](/notifications/github_reference.md).

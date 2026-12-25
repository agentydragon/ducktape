# Dashboard follow-ups

- [ ] Replace the one-second AI quota presentation loop with a watch that sends
      an initial snapshot, then deltas when readings, accounts or source health
      change. Keep heartbeats separate. Send absolute deadlines so the web and GNOME
      clients can update countdowns and staleness locally. Resynchronize from a full
      snapshot after a reconnect or missed revision. Verify that an idle subscriber
      receives no redundant views over SSE or D-Bus and that provider polling stays
      independent of the number of subscribers.

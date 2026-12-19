# skills TODO

- **Per-host skill routing.** `agentScopes` in `nix/home/skills.nix` already routes a
  skill to specific agent homes; every host still gets the same set. If a skill should
  deploy only to some hosts, add that selection beside `agentScopes`.

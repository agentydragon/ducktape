# TODO — Agentplane egress proxy

## Give agents scoped Authentik inspection through Agentplane

- [ ] Decide whether agents need one or more narrowly scoped Authentik service accounts for
      inspection, then make their credentials available through Agentplane credential
      substitution in the egress proxy (<SPEC.md>). Define the endpoint and permission scope,
      and keep raw Authentik tokens out of agent-readable Kubernetes Secrets.

## Consider an explicit whoami RPC

- [ ] An agent reads its own Identity name and UID from `EgressRulesService.GetRules`, a rules call that
      happens to carry the caller (<SPEC.md>). Consider a dedicated caller-introspection RPC
      (`whoami`: Identity name and UID, and the Environment and credential it resolved from), probably
      on a service every workload already reaches, with an `agentplane whoami` command. Weigh it
      against keeping the field on `GetRules`: a separate RPC gives the CLI a stable,
      discoverable surface and lets the rules API stay about rules; the cost is a new method and
      authorization entry for data the rules call already returns.

## Improve GitHub stack test coverage and reuse

- [ ] Extend the [proxy test harness](internal/proxy/protocol_rules_test.go) with a fake HTTPS
      GitHub server for stack operations. Drive list, get, create, and append through the proxy
      with [go-github v93](https://github.com/google/go-github/blob/v93.0.0/github/pulls_stacks.go),
      which GitHub Observer already uses. Check credential substitution on lookups and allowed
      writes, and verify that a denied append to a stack with an ineligible existing member sends
      no write upstream. Use the same SDK for a live smoke test when a suitable grant is available.
- [ ] Evaluate reusing go-github response types for stack and PR lookups if they simplify decoding
      without weakening fail-closed checks. Keep the proxy's route allowlist, strict write-body
      validation, and bounded lookup transport that does not follow redirects. Share response
      fixtures or schema helpers with [GitHub Observer](../github_observer/docs/architecture.md)
      where the tests overlap; keep GitHub App authentication and egress credential substitution
      separate.
- [ ] Consider a shared read-side GitHub mirror if consumers duplicate polling or encounter rate
      limits. Start by evaluating GitHub Observer's existing observations, including their access
      scope and freshness. Keep live GitHub lookups for stack-write authorization so stale
      membership, PR state, or auto-merge settings cannot authorize a write.

## Extend Git smart HTTP where workflows need it

- [ ] Consider opt-in support for Git push options (`git push -o`). Parse and bound the separate
      option section and allow only reviewed options for the upstream, since options can change CI
      behavior or create merge requests. Verify the whole request before forwarding it.
- [ ] Add Git LFS when a repository needs it. Scope the batch API to the authorized repository
      and enforce separate destination and credential rules for object transfers, including URLs
      returned by the server. Test upload and download without forwarding repository credentials
      to a separate storage host.

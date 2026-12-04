# TODO — Agentplane egress proxy

## Give agents scoped Authentik inspection through Agentplane

- [ ] Decide whether agents need one or more narrowly scoped Authentik service accounts for
      inspection, then make their credentials available through Agentplane credential
      substitution in the egress proxy (<SPEC.md>). Define the endpoint and permission scope,
      and keep raw Authentik tokens out of agent-readable Kubernetes Secrets.

## Consider an explicit whoami RPC

- [ ] An agent reads its own Identity name and UID from `EgressRules.GetRules`, a rules call that
      happens to carry the caller (<SPEC.md>). Consider a dedicated caller-introspection RPC
      (`whoami`: Identity name and UID, and the Sandbox and credential it resolved from), probably
      on a service every workload already reaches, with an `agentplane whoami` command. Weigh it
      against keeping the field on `GetRules`: a separate RPC gives the CLI a stable,
      discoverable surface and lets the rules API stay about rules; the cost is a new method and
      authorization entry for data the rules call already returns.

# Relational order check

A spike: decide whether two orders of the same statements are equivalent by running both side by side. One algorithm
replaces a list of rules for particular statement forms. Nothing outside this directory calls it.

- [`Effect.lean`](Relational/Effect.lean) summarizes what a run of statements reads, writes, throws and costs. Two
  orders without unknown statements are equal if their summaries coincide.
- [`Product.lean`](Relational/Product.lean) runs both orders and synchronizes them at every statement that neither can
  follow. After such a statement, [`Known`](../../checker/Checker/Machine/Footprint/Known.lean) havocs escaped memory and
  keeps local memory.
- [`Certify.lean`](Relational/Certify.lean) lifts the result to linked programs, at `all-outcomes`.
- [`Refusal.lean`](Relational/Refusal.lean) explains a refusal.

Every accepted pair comes with a proof. [`orders_test`](Relational/Test.lean) lists accepted and refused pairs and logs
each explanation. See the [glossary](GLOSSARY.md) for the terms and the [plan](PLAN.md) for what comes next.

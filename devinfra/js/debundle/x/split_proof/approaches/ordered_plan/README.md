# Explicit ordered-plan approach

This directory owns the current workflow in which a caller supplies a source
deployment, a placement specification, and a certificate describing the
proposed module plan.

The approach includes:

- the `lowersplit` and `split_diagnostic` entry points;
- deployment, placement, and certificate loading;
- the ordered-plan construction and artifact checker;
- the JavaScript test harness for writing those inputs;
- linked and artifact fixtures for this workflow.

The CoreJS evaluator, ESTree frontend, effects analysis, and generic model
theorems remain outside this directory so another approach can use them with
different inputs and proof mechanics.

The approach is intentionally one experiment. Its certificate format and
whole-plan input contract should not become a shared interface merely because
they are the first implementation. New workflows should get their own
directory and entry point, then share only semantic types and theorems that
both workflows actually need.

# Augur prior-art notes

Augur is closest to a dynamic household microsimulation driven by an economic
scenario generator. It samples exogenous paths first, then the caller runs a
deterministic `World` on each path. The caller owns sampling, policy and the
rollout loop; Augur supplies the financial building blocks ([README](../README.md#using-augur)).

## Useful prior art

- **QuantLib**: separate path generation, pathwise evaluation and sample
  statistics ([docs](https://www.quantlib.org/docs.shtml),
  [PathGenerator](https://codebrowser.dev/quantlib/quantlib/ql/methods/montecarlo/pathgenerator.hpp.html),
  [PathPricer](https://quantlib.js.org/docs/classes/_ql_methods_montecarlo_pathpricer_.pathpricer.html),
  [McSimulation](https://quantlib.js.org/docs/classes/_ql_pricingengines_mcsimulation_.mcsimulation.html)).
  Augur applies the split to household finance rather than derivatives.
- **Open Source Risk Engine**: explicit path identity, market data, scenario
  generation, replay and reporting ([repository](https://github.com/OpenSourceRisk/Engine),
  [docs](https://opensourcerisk.org/documentation/),
  [scenario reference](https://www.opensourcerisk.org/docs/orea/group__scenario.html)).
  The Augur caller owns each run; there is no run facade.
- **OpenFisca and PolicyEngine**: perioded parameters, entities and traceable
  rule calculations ([OpenFisca concepts](https://openfisca.org/doc/key-concepts/index.html),
  [systems](https://openfisca.org/doc/key-concepts/tax_and_benefit_system.html),
  [variables](https://openfisca.org/doc/key-concepts/variables.html),
  [parameters](https://openfisca.org/doc/key-concepts/parameters.html),
  [simulation](https://openfisca.org/doc/key-concepts/simulation.html),
  [reforms](https://openfisca.org/doc/key-concepts/reforms.html),
  [PolicyEngine Core](https://policyengine.github.io/policyengine-core/intro.html),
  [PolicyEngine US](https://policyengine.github.io/policyengine-us/)).
  Augur's monthly liquidity and settlement remain in its own simulator.
- **Tax-Calculator**: annual filing-unit calculations and a possible federal
  validation oracle ([docs](https://taxcalc.pslmodels.org/index.html),
  [data](https://taxcalc.pslmodels.org/usage/data.html),
  [CLI](https://taxcalc.pslmodels.org/guide/cli.html),
  [parameters](https://taxcalc.pslmodels.org/api/parameters.html)). It does not
  own Augur's monthly tax cashflows or property lifecycle.
- **Dynamic microsimulation literature**: validate data, calibration,
  parameters, algorithms and interactions; avoid early complexity ([survey](https://www.microsimulation.pub/articles/00082),
  [policy analysis](https://microsimulation.pub/articles/00256),
  [challenges](https://microsimulation.pub/articles/00280)). Augur's `study/`
  reproductions provide its current historical checks.
- **Mesa and SimPy**: vocabulary for agents, schedules and events ([Mesa](https://mesa.readthedocs.io/),
  [SimPy API](https://simpy.readthedocs.io/en/3.0.8/api_reference/simpy.html)).
  Augur uses typed actors and a fixed monthly lifecycle, not a general
  framework.
- **SR 11-7 and BCBS 239**: intended use, limitations, validation, data quality
  and reproducibility ([SR 11-7](https://www.federalreserve.gov/frrs/guidance/supervisory-guidance-on-model-risk-management.htm),
  [BCBS 239](https://www.bis.org/publ/bcbs239.htm)). These are references, not
  requirements for this personal simulator.

## Open work

- Replace formatted `cause_id` strings with typed causes that link journal
  entries to claims, actions, scheduled flows, opportunities or opening facts.
- Support dated tax-law changes instead of holding one `law_year` flat or
  CPI-indexing it into future years.
- Cross-check annual tax facts against an external oracle. The [tax-engine
  evaluation](../sim/docs/tax_engine_evaluation.md) recommends Tax-Calculator
  first for federal calculations; no oracle is currently imported.
- Define evidence required to promote a fitted provider from `x/models/` into
  core: intended use, limits, holdout and rolling-origin scores, stress cases
  and sensitivity of household outcomes to major assumptions. Checked-in fits
  use sanity-band gates; they do not define a provider-promotion threshold.

Training-source manifests remain outside fitted artifacts; an operator may
record the inputs beside a fit when exact-input reproduction is needed. Reported
results still need their sampler, fit window, evidence series, policy and
instrument construction ([Augur conventions](../AGENTS.md#provenance-of-a-reported-number)).

Augur's other durable choices live in the [simulator design](../sim/DESIGN.md#rejected-designs)
and [repository conventions](../AGENTS.md#conventions); this note does not
duplicate their rejected designs or anti-goals.

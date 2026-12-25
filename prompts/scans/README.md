# Code scans

Give the agent a scan and target tree. [Review workflow](../shared_context.md) · [Writing a scan](../PHILOSOPHY.md)

## Data models and boundaries

- [API design](api_model_design.md) · [Derived fields](denormalized_computed_fields.md) · [Timestamp names](timestamp_naming.md)
- [Class vs dataclass vs model](missing_dataclass_pydantic.md) · [Pydantic pitfalls](pydantic_antipatterns.md) · [Manual serialization](manual_serde_needs_pydantic.md)
- [String categories](stringly_typed.md) · [Defaults](suspicious_defaults.md) · [Nullability](suspicious_nullability.md)

## Types and libraries

- [Loose types](overly_loose_typing.md) · [Library types](library_type_misuse.md) · [Mypy workarounds](mypy_appeasing_code.md) · [Suppressions](type_ignore_suppressions.md)
- [FastMCP docs](fastmcp_documentation_patterns.md) · [pygit2](pygit2_patterns.md)

## Control flow and tests

- [Asyncio](asyncio_antipatterns.md) · [Swallowed errors](error_swallowing.md)
- [Imperative loops](functional_over_imperative.md) · [`more_itertools`](more_itertools.md) · [Assignment expressions](walrus_get_pattern.md)
- [Fixtures](pytest_fixtures_antipatterns.md) · [Test classes](useless_test_classes.md) · [Assertions](test_assertions.md)

## Structure and readability

- [Duplication](code_duplication.md) · [Forwarders](trivial_forwarders.md) · [Legacy aliases](legacy_aliases.md) · [Method vs function](methods_vs_freestanding.md)
- [Naming](identifier_naming.md) · [Verbosity](unnecessary_verbosity.md) · [Comments and docs](useless_comments_and_docs.md)

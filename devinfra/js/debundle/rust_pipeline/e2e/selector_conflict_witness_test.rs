//! E2E coverage for the ownership witnesses attached to selectors that resolve
//! to the same source unit. These fixtures drive the real CLI with small
//! synthetic JavaScript.

use debundle_e2e_graph_support::GraphFixture;
use debundle_e2e_support::{
    BindingGroup, FixtureOpts, Member, find_outcome, logical_module,
    logical_module_with_binding_groups, outcomes, read_selector_outcomes,
    run_dry_run_rejection_fixture, run_source_only_validate_json, validate_json,
};
use serde_json::{Value, json};

fn duplicate_singletons_fixture() -> FixtureOpts<'static> {
    FixtureOpts::new(
        "function actual() { return \"shared\"; }\n",
        vec![
            logical_module(
                "conflicts/left",
                &[Member::source_alpha(
                    "Left",
                    "function selected() { return \"shared\"; }",
                )],
            ),
            logical_module(
                "conflicts/right",
                &[Member::source_alpha(
                    "Right",
                    "function selected() { return \"shared\"; }",
                )],
            ),
        ],
    )
}

fn witness(record: &Value) -> &Value {
    record["outcome"]["witness"]
        .as_object()
        .map(|_| &record["outcome"]["witness"])
        .unwrap_or_else(|| panic!("expected an ownership witness: {record:#}"))
}

#[test]
fn duplicate_singletons_report_the_same_group_and_ownership_witness() {
    let rejected = run_dry_run_rejection_fixture(duplicate_singletons_fixture());
    let outcomes = read_selector_outcomes(&rejected.report_root);
    let left = find_outcome(&outcomes, "unsatisfiable", "Left");
    let right = find_outcome(&outcomes, "unsatisfiable", "Right");
    let expected = json!({
        "kind": "unsatisfiable",
        "group": {"logical_module": "conflicts/left", "entity": {"export": "Left"}},
        "witness": {
            "selectors": [
                {"logical_module": "conflicts/left", "entity": {"export": "Left"}},
                {"logical_module": "conflicts/right", "entity": {"export": "Right"}},
            ],
            "source_units": [{"source_unit": 0, "body_index": 0, "bindings": ["actual"]}],
        },
    });
    assert_eq!(left["outcome"], expected, "{left:#}");
    assert_eq!(right["outcome"], expected, "{right:#}");
    assert!(
        rejected
            .stderr
            .contains("participates in ownership conflict"),
        "{}",
        rejected.stderr
    );

    let validate = validate_json(duplicate_singletons_fixture());
    assert_eq!(validate["outcomes"], json!([left, right]), "{validate:#}");
}

#[test]
fn multi_binding_groups_contribute_one_exclusivity_representative() {
    let rejected = run_dry_run_rejection_fixture(FixtureOpts::new(
        "const a = 0, b = 0;\nconsole.log(a, b);\n",
        vec![
            logical_module_with_binding_groups(
                "multi/left",
                &[],
                &[BindingGroup::source_alpha(
                    "const first = 0, second = 0;",
                    &[("first", "LeftOne"), ("second", "LeftTwo")],
                )],
            ),
            logical_module_with_binding_groups(
                "multi/right",
                &[],
                &[BindingGroup::source_alpha(
                    "const first = 0, second = 0;",
                    &[("first", "RightOne"), ("second", "RightTwo")],
                )],
            ),
        ],
    ));
    let outcomes = read_selector_outcomes(&rejected.report_root);
    let first = find_outcome(&outcomes, "unsatisfiable", "LeftOne");
    let conflict = witness(first);
    assert_eq!(
        conflict["selectors"],
        json!([
            {"logical_module": "multi/left", "entity": {"export": "LeftOne"}},
            {"logical_module": "multi/right", "entity": {"export": "RightOne"}},
        ]),
        "grouped bindings from one source match are one ownership claim: {first:#}"
    );
    assert_eq!(
        conflict["source_units"],
        json!([{"source_unit": 0, "body_index": 0, "bindings": ["a"]}]),
        "the witness should use each source group's existing exclusivity representative: {first:#}"
    );
    for export in ["LeftTwo", "RightOne", "RightTwo"] {
        assert_eq!(
            &find_outcome(&outcomes, "unsatisfiable", export)["outcome"]["witness"],
            conflict,
            "all members share one group diagnostic"
        );
    }
}

fn without_chunk(record: &Value) -> Value {
    let mut record = record.clone();
    record
        .as_object_mut()
        .expect("selector outcome is an object")
        .remove("chunk");
    record
}

#[test]
fn source_only_validate_preserves_the_serialized_witness() {
    const SOURCE: &str = "function actual() { return \"shared\"; }\n";
    let tree = GraphFixture::rejected(
        SOURCE,
        &[
            (
                "conflicts/left.yaml",
                "source_matches:\n  - match: 'function selected() { return \"shared\"; }'\n    bindings:\n      - local: selected\n        name: Left\n",
            ),
            (
                "conflicts/right.yaml",
                "source_matches:\n  - match: 'function selected() { return \"shared\"; }'\n    bindings:\n      - local: selected\n        name: Right\n",
            ),
        ],
    );
    let source_report = run_source_only_validate_json(&tree.modules, &tree.source_path());
    let source_records = outcomes(&source_report)
        .iter()
        .map(without_chunk)
        .collect::<Vec<_>>();

    let spec_report = validate_json(duplicate_singletons_fixture());
    let spec_records = outcomes(&spec_report)
        .iter()
        .map(without_chunk)
        .collect::<Vec<_>>();
    assert_eq!(
        source_records, spec_records,
        "source-only and --spec validation disagree"
    );
}

/// `UseA` and `UseB` each match `a` and `b`; resolving `Target` to `first`
/// narrows both to `a`, where they collide.
#[test]
fn selectors_narrowed_onto_one_unit_by_a_reference_collide() {
    let report = validate_json(FixtureOpts::new(
        "function first() { return 1; } function second() { return 2; } \
         const a = () => first(); const b = () => second();",
        vec![
            logical_module(
                "anchor",
                &[Member::source_alpha(
                    "Target",
                    "function selected() { return 1; }",
                )],
            ),
            logical_module(
                "use_a",
                &[Member::source_alpha("UseA", "const use = () => Target();")],
            ),
            logical_module(
                "use_b",
                &[Member::source_alpha("UseB", "const use = () => Target();")],
            ),
        ],
    ));
    for name in ["UseA", "UseB"] {
        let record = find_outcome(outcomes(&report), "unsatisfiable", name);
        assert_eq!(
            witness(record),
            &json!({
                "selectors": [
                    {"logical_module": "use_a", "entity": {"export": "UseA"}},
                    {"logical_module": "use_b", "entity": {"export": "UseB"}},
                ],
                "source_units": [{"source_unit": 2, "body_index": 2, "bindings": ["a"]}],
            }),
            "{record:#}"
        );
    }
}

//! A selector must be unique on its own candidates. Two byte-identical
//! functions are not told apart by another selector claiming one of them,
//! only by pinning each through its own use site.

use debundle_e2e_support::saved_analysis::command;
use debundle_e2e_support::*;
use serde_json::{Value, json};
use std::fs;

const SOURCE: &str = r#"function first() {
  return "shared";
}
function second() {
  return "shared";
}
console.log("special", second);
console.log(first());
"#;

/// `Special` is pinned by its use site; `Plain` matches both copies.
fn special_by_use_site() -> BindingGroup {
    BindingGroup::source_alpha(r#"console.log("special", s);"#, &[("s", "Special")])
}

/// `Special` takes `second`, which leaves `Plain` ambiguous.
fn elimination_fixture() -> FixtureOpts<'static> {
    FixtureOpts::new(
        SOURCE,
        vec![
            logical_module(
                "copies/plain",
                &[Member::source_alpha(
                    "Plain",
                    "function f() {\n  return \"shared\";\n}",
                )],
            ),
            logical_module_with_binding_groups("copies/special", &[], &[special_by_use_site()]),
        ],
    )
}

/// Both copies are pinned by their own use sites.
fn use_site_fixture() -> FixtureOpts<'static> {
    FixtureOpts::new(
        SOURCE,
        vec![
            logical_module_with_binding_groups(
                "copies/plain",
                &[],
                &[BindingGroup::source_alpha(
                    "console.log(p());",
                    &[("p", "Plain")],
                )],
            ),
            logical_module_with_binding_groups("copies/special", &[], &[special_by_use_site()]),
        ],
    )
}

/// `spec resolve-placement` over `opts`: its result, and the output it wrote.
fn resolve_placement(opts: FixtureOpts<'_>, extra: &[&str]) -> (CommandResult, Option<Value>) {
    let fixture = write_validate_fixture_spec(opts);
    let out = fixture.workspace().path().join("resolved.json");
    let mut args = vec![
        "spec",
        "resolve-placement",
        "--spec",
        fixture.spec_path.to_str().unwrap(),
        "--chunk",
        "static/app",
        "--out",
        out.to_str().unwrap(),
    ];
    args.extend(extra);
    let result = command(&args);
    let output = out
        .exists()
        .then(|| serde_json::from_slice(&fs::read(&out).unwrap()).unwrap());
    (result, output)
}

fn assert_both_copies_claimed(output: Option<Value>) {
    let output = output.expect("resolved placement output");
    assert_eq!(output["units"][0]["members"], json!({"first": "Plain"}));
    assert_eq!(output["units"][1]["members"], json!({"second": "Special"}));
}

#[test]
fn another_selectors_claim_leaves_a_selector_ambiguous() {
    let (result, output) = resolve_placement(elimination_fixture(), &[]);
    assert!(!result.status.success(), "{}", result.stderr);
    assert_eq!(output, None);

    let fixture = write_validate_fixture_spec(elimination_fixture());
    let validate = run_spec_validate(&fixture.spec_path, &["--format", "json"]);
    let report: Value = serde_json::from_str(&validate.stdout)
        .unwrap_or_else(|err| panic!("{err}: {}", validate.stdout));
    let [plain] = outcomes(&report) else {
        panic!("only `Plain` fails: {report:#}");
    };
    assert_eq!(
        plain["placement"]["entity"],
        json!({"export": "Plain"}),
        "{plain:#}"
    );
    assert_eq!(plain["severity"], "error", "{plain:#}");
    assert_eq!(plain["outcome"]["kind"], "ambiguous", "{plain:#}");
    assert_eq!(
        plain["outcome"]["candidates"],
        json!([
            {"body_index": 0, "binding": "first"},
            {"body_index": 1, "binding": "second"},
        ]),
        "{plain:#}"
    );
}

#[test]
fn use_site_anchors_tell_byte_identical_copies_apart() {
    let (result, output) = resolve_placement(use_site_fixture(), &[]);
    assert!(result.status.success(), "{}", result.stderr);
    assert_both_copies_claimed(output);
}

/// `--outcomes-out` beside `--out`: the command's result and the outcome of
/// each entity by export name.
fn resolve_outcomes(opts: FixtureOpts<'_>) -> (CommandResult, Vec<(String, Value)>) {
    let workspace = tempfile::tempdir().unwrap();
    let path = workspace.path().join("outcomes.json");
    let (result, _) = resolve_placement(opts, &["--outcomes-out", path.to_str().unwrap()]);
    let report: Value = serde_json::from_slice(&fs::read(&path).unwrap()).unwrap();
    let outcomes = report
        .as_array()
        .unwrap()
        .iter()
        .map(|row| {
            (
                row["placement"]["entity"]["export"]
                    .as_str()
                    .unwrap()
                    .to_string(),
                row["outcome"].clone(),
            )
        })
        .collect();
    (result, outcomes)
}

#[test]
fn outcomes_out_records_how_each_selector_resolved() {
    let (result, outcomes) = resolve_outcomes(use_site_fixture());
    assert!(result.status.success(), "{}", result.stderr);
    let [(plain, plain_outcome), (special, special_outcome)] = outcomes.as_slice() else {
        panic!("{outcomes:#?}");
    };
    assert_eq!((plain.as_str(), special.as_str()), ("Plain", "Special"));
    assert_eq!(plain_outcome["resolved_by"]["by"], "own_selector");
    assert_eq!(special_outcome["resolved_by"]["by"], "own_selector");
}

#[test]
fn outcomes_out_is_written_when_a_claim_fails() {
    let (result, outcomes) = resolve_outcomes(elimination_fixture());
    assert!(!result.status.success(), "{}", result.stderr);
    let plain = outcomes
        .iter()
        .find(|(name, _)| name == "Plain")
        .unwrap_or_else(|| panic!("{outcomes:#?}"));
    assert_eq!(plain.1["kind"], "ambiguous");
}

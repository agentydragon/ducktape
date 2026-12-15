//! Each release binary resolves selectors when copied alone into an empty
//! directory and run with an empty environment.

use debundle_e2e_support::{
    CommandResult, FixtureOpts, Member, StandaloneDebundle, assert_module_source, logical_module,
    write_validate_fixture_spec,
};

fn routes_fixture() -> FixtureOpts<'static> {
    let source = r#"function sharedRead(input, key) {
  return input[key] ?? "";
}

function route0(input) {
  return sharedRead(input, "slot-0");
}

function route1(input) {
  return sharedRead(input, "slot-1");
}

console.log(route1({ "slot-1": "ok" }));
export { route0, route1 };
"#;
    let selector = |key: &str| {
        format!(
            r#"function target(input) {{
  return sharedRead(input, {key});
}}"#
        )
    };
    FixtureOpts::new(
        source,
        vec![
            logical_module(
                "routes/mod_a",
                &[Member::source_alpha_target(
                    "RouteA",
                    "target",
                    selector(r#""slot-0""#),
                )],
            ),
            logical_module(
                "routes/mod_b",
                &[Member::source_alpha_target(
                    "RouteB",
                    "target",
                    selector(r#""slot-1""#),
                )],
            ),
        ],
    )
    .with_import_order(&["routes/mod_a", "routes/mod_b", "residual"])
}

fn assert_success(command: &str, result: &CommandResult) {
    assert!(
        result.status.success(),
        "{command} exited {:?}\nstdout:\n{}\nstderr:\n{}",
        result.status.code(),
        result.stdout,
        result.stderr,
    );
}

#[test]
fn standalone_binaries_resolve_selectors_for_validate_and_run() {
    let debundle = StandaloneDebundle::install_cli();
    let runner = StandaloneDebundle::install_runner();
    let fixture = write_validate_fixture_spec(routes_fixture());
    let spec = fixture.spec_path.to_str().unwrap();

    assert_success(
        "spec validate",
        &debundle.run(&["spec", "validate", "--spec", spec]),
    );
    assert_success("debundle-run", &runner.run(&["--spec", spec]));

    assert_module_source(
        &fixture.spec_path.parent().unwrap().join("out/app"),
        "static/app/modules/routes/mod_b.js",
        &["slot-1"],
        &["slot-0"],
    );
}

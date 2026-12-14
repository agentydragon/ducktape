//! A narrowly selected native call can retain the existing call model while
//! unknown receiver writes elsewhere in the provider remain visible.

mod encoder_input;
mod set_frontier;
mod set_protocol;
mod symbol_input;

use analysis_vocabulary::inputs::NativeInputKind;
use analysis_vocabulary::report_schema::NativeOperationInputUse;
use debundle_e2e_support::*;
use graph::report::DependencyGraphReport;

const SOURCE: &str = "import { reflect } from './reflect.js';\nglobalThis.saved = () => factory();\nconst marker = Symbol('marker');\nfunction factory() { return LaterError; }\nclass LaterError extends Error {}\nconst made = factory();\nglobalThis.unrelatedKey = 'safe';\nconsole.log(marker.description, made.name, globalThis.unrelatedKey);\nexport { marker, factory, LaterError, reflect };\n";

fn selected_native_input(
    source: &str,
    declaration: &str,
    binding: &str,
    operation: NativeOperationKind,
) -> NativeOperationInputContract {
    native_operation_input(
        source,
        declared_source_unit(declaration.trim(), binding),
        operation,
        "Neutral fixture audits this exact native operation.",
    )
}

fn rejected_opts<'a>(
    source: &'a str,
    selected_binding: &'static str,
    input: NativeOperationInputContract,
) -> FixtureOpts<'a> {
    FixtureOpts::new(
        source,
        vec![logical_module("selected", &[Member::new(selected_binding)])],
    )
    .with_native_operation_inputs("static/app", vec![input])
}

fn native_uses(graph: &DependencyGraphReport) -> impl Iterator<Item = &NativeOperationInputUse> {
    graph
        .nodes
        .iter()
        .filter_map(|node| node.synchronous_execution.as_ref())
        .flat_map(|execution| &execution.native_operation_input_uses)
}

fn only_native_use<'a>(
    graph: &'a DependencyGraphReport,
    binding: &str,
    operation: NativeOperationKind,
) -> &'a NativeOperationInputUse {
    let mut uses = native_uses(graph);
    let site = uses
        .next()
        .unwrap_or_else(|| panic!("missing native use for {binding}: {graph:#?}"));
    assert!(
        uses.next().is_none(),
        "expected only {binding} to use a native input: {graph:#?}"
    );
    assert_eq!(site.evidence.selected_binding, binding);
    assert_eq!(site.evidence.reference.input_index, 0);
    assert_eq!(site.evidence.reference.defining_chunk, "static/app");
    assert_eq!(
        site.evidence.operation,
        NativeInputKind::Operation(operation)
    );
    site
}

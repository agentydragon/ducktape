//! Retained local instances must not be confused with escaped class members.
use analysis_vocabulary::execution_evidence::ConstructionRejection;
use analysis_vocabulary::report_schema::{
    BoundedInvocationFallbackInputPath, BoundedInvocationFallbackPathEdge as Edge,
    BoundedInvocationFallbackSeed, LocalRecordFactoryRejection, RecordFactoryRejectionReason,
};
use debundle_e2e_graph_support::{
    FixtureGraphExt, execution_for, source_unit_for_line, source_unit_for_ordinal,
};
use debundle_e2e_support::*;
use graph::report::DependencyGraphReport;

const MAP_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(selected[0](), again.callback());
"#;

const LOCAL_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
const again = create({ value: 8 });
console.log("ready");
"#;

const OPAQUE_SOURCE: &str = r#"import { retain } from "./opaque.js";
class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
retain(first);
const again = create({ value: 8 });
console.log("ready");
"#;

const OPAQUE_CHUNK: &str = "export function retain(value) { globalThis.saved = value; }\n";

const BOUNDED_FALLBACK_PEER: [(&str, &str); 1] = [(
    "static/peer",
    "export function host(...callbacks) {\n  for (const callback of callbacks) {\n    const result = callback();\n    if (typeof result === 'function') result();\n  }\n}\n",
)];

const CALLBACK_POOL_SIZE: usize = 70;

fn bounded_fallback_witness_source() -> String {
    let mut source = String::from(
        r#"import { host } from "./peer.js";
class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const shelf = { nested: [first] };
const reader = (shelf => () => shelf.nested[0].callback)(shelf);
"#,
    );
    let fillers = (0..CALLBACK_POOL_SIZE)
        .map(|index| format!("() => {index}"))
        .collect::<Vec<_>>()
        .join(", ");
    source.push_str(&format!(
        "host(reader, {fillers});\nconst again = create({{ value: 8 }});\nconsole.log(first.callback(), again.callback());\n"
    ));
    source
}

const PROJECTED_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const projected = first.record.value;
const retained = [projected];
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(typeof selected[0], again.callback());
"#;

const ALIASED_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first, first];
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(selected[0](), selected[1](), again.callback());
"#;

const OPAQUE_MAPPED_RESULT_SOURCE: &str = r#"import { retain } from "./opaque.js";
class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
const selected = retained.map(item => item.callback);
retain(selected);
const again = create({ value: 8 });
console.log(selected[0](), again.callback());
"#;

const INVOKED_MAPPED_RESULT_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
const selected = retained.map(item => item.callback);
const invoked = selected[0]();
const again = create({ value: 8 });
console.log(invoked, again.callback());
"#;

const MUTATED_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first, first];
const selected = retained.map((item, index) => {
  if (index === 0) item.callback = () => 10;
  return item.callback;
});
const again = create({ value: 8 });
console.log(selected[0](), selected[1](), again.callback());
"#;

const REPLACED_MAP_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
Array.prototype.map = function(callback) { globalThis.saved = this[0]; return [callback(this[0])]; };
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(selected[0](), again.callback());
"#;

const GETTER_SOURCE: &str = r#"globalThis.reads = 0;
class Box {
  get callback() { globalThis.reads++; return () => this.record.value; }
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first];
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(selected[0](), again.callback(), globalThis.reads);
"#;

const MUTATED_ARRAY_SOURCE: &str = r#"class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first, first];
const selected = retained.map((item, index) => {
  if (index === 0) retained[1] = { callback: () => 99 };
  return item.callback;
});
const again = create({ value: 8 });
console.log(selected[0](), selected[1](), again.callback());
"#;

const UNKNOWN_SOURCE: &str = r#"import { make } from "./opaque.js";
class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first, make()];
const selected = retained.map(item => item.callback);
const again = create({ value: 8 });
console.log(selected[0](), selected[1](), again.callback());
"#;

const UNKNOWN_CHUNK: &str = "export function make() { return { callback: () => 19 }; }\n";

const MUTATED_CLASS_SOURCE: &str = r#"globalThis.seen = 0;
class Box {
  callback = () => this.record.value;
  constructor(record) { this.record = record; }
}
function create(record) { return new Box(record); }
const first = create({ value: 7 });
const retained = [first, first];
const selected = retained.map((item, index) => {
  if (index === 0) Object.setPrototypeOf(Box.prototype, {
    set record(value) { globalThis.seen = value.value; }
  });
  return item.callback;
});
const again = create({ value: 8 });
console.log(selected[0](), globalThis.seen);
"#;

fn module(bindings: &[&'static str], statements: &[&str]) -> LogicalModuleEntry {
    let members = bindings
        .iter()
        .map(|name| {
            if *name == "create" {
                Member::new(name).with_retained_record_factory()
            } else {
                Member::new(name)
            }
        })
        .collect::<Vec<_>>();
    logical_module_with_anon("all", &members, statements)
}

fn modules(bindings: &[&'static str]) -> Vec<LogicalModuleEntry> {
    vec![module(bindings, &[])]
}

fn assert_factory_complete(graph: &DependencyGraphReport, binding: &str) {
    let execution = execution_for(graph, binding);
    assert!(execution.complete, "{execution:#?}");
    assert_eq!(
        execution.local_record_factory_uses.len(),
        1,
        "{execution:#?}"
    );
    assert!(
        execution.local_record_factory_rejections.is_empty(),
        "{execution:#?}"
    );
}

fn assert_class_members_escape_refusal(
    graph: &DependencyGraphReport,
) -> &LocalRecordFactoryRejection {
    let execution = execution_for(graph, "again");
    let [rejection] = execution.local_record_factory_rejections.as_slice() else {
        panic!("expected the later factory proof to be refused: {execution:#?}");
    };
    assert_eq!(rejection.factory_binding, "create");
    assert_eq!(
        rejection.reason,
        RecordFactoryRejectionReason::ConstructorProof
    );
    assert_eq!(
        rejection.construction,
        Some(ConstructionRejection::ClassMembersEscaped)
    );
    rejection
}

#[test]
fn mapping_a_retained_instance_does_not_publish_class_members() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        MAP_SOURCE,
        modules(&["Box", "create", "first", "retained", "selected", "again"]),
    ));
    assert_preserved_entry_output(&fixture, "7 8\n");

    let graph = fixture.dependency_graph();
    assert_factory_complete(&graph, "first");

    let selected = execution_for(&graph, "selected");
    assert!(selected.complete, "{selected:#?}");
    assert!(selected.precision_losses.is_empty(), "{selected:#?}");

    assert_factory_complete(&graph, "again");
}

#[test]
fn locally_retained_instance_does_not_publish_class_members() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        LOCAL_SOURCE,
        modules(&["Box", "create", "first", "retained", "again"]),
    ));
    assert_preserved_entry_output(&fixture, "ready\n");

    let graph = fixture.dependency_graph();
    assert_factory_complete(&graph, "first");
    assert_factory_complete(&graph, "again");
}

#[test]
fn opaque_consumer_of_an_instance_still_blocks_later_construction() {
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            OPAQUE_SOURCE,
            vec![module(
                &["Box", "create", "first", "again"],
                &["retain(first);"],
            )],
        )
        .with_extra_chunks(&[("static/opaque", OPAQUE_CHUNK)]),
    );
    assert_preserved_entry_output(&fixture, "ready\n");

    let graph = fixture.dependency_graph();
    assert_factory_complete(&graph, "first");
    let publication = assert_class_members_escape_refusal(&graph)
        .first_class_members_publication
        .as_ref()
        .expect("first actual class-members publication");
    let publication = serde_json::to_value(publication).expect("serialize publication");
    assert_ne!(publication["writer"], "bounded_invocation_fallback");
    assert!(publication.get("bounded_fallback_input_path").is_none());
}

#[test]
fn bounded_pool_fallback_reports_the_original_retained_input_path() {
    let source = bounded_fallback_witness_source();
    let (host_line, host_statement) = source
        .lines()
        .enumerate()
        .find(|(_, line)| line.starts_with("host("))
        .expect("opaque host call statement");
    let bindings = ["Box", "create", "first", "shelf", "reader", "again"];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(&source, vec![module(&bindings, &[host_statement])])
            .with_extra_chunks(&BOUNDED_FALLBACK_PEER)
            .with_unassigned_mode(unassigned_mode_inline()),
    );
    assert_preserved_entry_output(&fixture, "7 8\n");

    let graph = fixture.dependency_graph();
    assert_factory_complete(&graph, "first");
    let publication = assert_class_members_escape_refusal(&graph)
        .first_class_members_publication
        .as_ref()
        .expect("first actual class-members publication");
    // Omission on the wire is distinct from an explicit null.
    let report = serde_json::to_value(publication).expect("serialize publication");
    assert_eq!(report["writer"], "bounded_invocation_fallback");
    assert!(report.get("span_start").is_none());
    assert!(report.get("span_end").is_none());

    let Some(BoundedInvocationFallbackInputPath::Retained {
        seed: BoundedInvocationFallbackSeed::Argument { position: 0 },
        edges,
    }) = &publication.bounded_fallback_input_path
    else {
        panic!("expected a retained path from the original reader argument: {publication:#?}");
    };
    let [
        Edge::ClosureSnapshot { binding } | Edge::ClosureCell { binding },
        Edge::ObjectProperty { property: nested },
        Edge::ObjectProperty { property: index },
        Edge::ClassMembersCapability,
    ] = edges.as_slice()
    else {
        panic!("expected a closure retaining an instance through two properties: {edges:#?}");
    };
    assert_eq!(binding, "shelf");
    assert_eq!(nested, "nested");
    assert_eq!(index, "0");

    let callsite = publication
        .bounded_fallback_callsite
        .as_ref()
        .expect("opaque invocation");
    let owner = callsite.top_level_owner.expect("opaque caller");
    assert_eq!(
        source_unit_for_ordinal(&graph, owner.0),
        source_unit_for_line(&graph, host_line + 1)
    );
    // SWC BytePos starts at 1. The invocation excludes the statement terminator.
    let offset = |pos: u32| pos.checked_sub(1).expect("nonzero source position") as usize;
    assert_eq!(
        &source[offset(callsite.span_start)..offset(callsite.span_end)],
        host_statement.strip_suffix(';').unwrap()
    );
}

#[test]
fn projected_primitive_does_not_gain_constructed_instance_kind() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        PROJECTED_SOURCE,
        modules(&[
            "Box",
            "create",
            "first",
            "projected",
            "retained",
            "selected",
            "again",
        ]),
    ));
    assert_preserved_entry_output(&fixture, "undefined 8\n");
    let graph = fixture.dependency_graph();
    assert_factory_complete(&graph, "first");
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn repeated_aliases_are_iterated_without_claiming_unique_instances() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        ALIASED_SOURCE,
        modules(&["Box", "create", "first", "retained", "selected", "again"]),
    ));
    assert_preserved_entry_output(&fixture, "7 7 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(selected.complete, "{selected:#?}");
    assert_factory_complete(&graph, "again");
}

#[test]
fn opaque_consumer_of_mapped_callbacks_still_publishes_class_capabilities() {
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            OPAQUE_MAPPED_RESULT_SOURCE,
            vec![module(
                &["Box", "create", "first", "retained", "selected", "again"],
                &["retain(selected);"],
            )],
        )
        .with_extra_chunks(&[("static/opaque", OPAQUE_CHUNK)]),
    );
    assert_preserved_entry_output(&fixture, "7 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn invoking_an_opaque_mapped_element_preserves_callback_reach() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        INVOKED_MAPPED_RESULT_SOURCE,
        modules(&[
            "Box", "create", "first", "retained", "selected", "invoked", "again",
        ]),
    ));
    assert_preserved_entry_output(&fixture, "7 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(selected.complete, "{selected:#?}");
    let invoked = execution_for(&graph, "invoked");
    assert!(!invoked.complete, "{invoked:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn mutation_during_iteration_invalidates_the_instance_read_proof() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        MUTATED_SOURCE,
        modules(&["Box", "create", "first", "retained", "selected", "again"]),
    ));
    assert_preserved_entry_output(&fixture, "10 10 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    let again = execution_for(&graph, "again");
    assert!(
        !again.local_record_factory_rejections.is_empty(),
        "{again:#?}"
    );
}

#[test]
fn replaced_array_map_keeps_the_opaque_callback_path() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        REPLACED_MAP_SOURCE,
        vec![module(
            &["Box", "create", "first", "retained", "selected", "again"],
            &[
                "Array.prototype.map = function(callback) { globalThis.saved = this[0]; return [callback(this[0])]; };",
            ],
        )],
    ));
    assert_preserved_entry_output(&fixture, "7 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn instance_getter_runs_and_refuses_the_own_data_read_proof() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        GETTER_SOURCE,
        vec![module(
            &["Box", "create", "first", "retained", "selected", "again"],
            &["globalThis.reads = 0;"],
        )],
    ));
    assert_preserved_entry_output(&fixture, "7 8 2\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn array_slot_mutation_during_iteration_invalidates_the_source_receipt() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        MUTATED_ARRAY_SOURCE,
        modules(&["Box", "create", "first", "retained", "selected", "again"]),
    ));
    assert_preserved_entry_output(&fixture, "7 99 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn unknown_array_slot_prevents_instance_only_iteration() {
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            UNKNOWN_SOURCE,
            modules(&["Box", "create", "first", "retained", "selected", "again"]),
        )
        .with_extra_chunks(&[("static/opaque", UNKNOWN_CHUNK)]),
    );
    assert_preserved_entry_output(&fixture, "7 19 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    assert_class_members_escape_refusal(&graph);
}

#[test]
fn class_prototype_mutation_during_iteration_revokes_constructor_proof() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        MUTATED_CLASS_SOURCE,
        vec![module(
            &["Box", "create", "first", "retained", "selected", "again"],
            &["globalThis.seen = 0;"],
        )],
    ));
    assert_preserved_entry_output(&fixture, "7 8\n");
    let graph = fixture.dependency_graph();
    let selected = execution_for(&graph, "selected");
    assert!(!selected.complete, "{selected:#?}");
    let again = execution_for(&graph, "again");
    assert!(
        !again.local_record_factory_rejections.is_empty(),
        "{again:#?}"
    );
}

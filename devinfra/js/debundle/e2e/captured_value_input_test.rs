//! Author-conditioned captured ordinary-object values stay bounded to one
//! stable provider binding and retain provenance through native checks.

use debundle_e2e_graph_support::FixtureGraphExt;
use debundle_e2e_support::*;
use serde_json::Value;

const PROVIDER: &str = "import { readLater } from './app.js';\nvar captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { get touched() { globalThis.runtimeSettings.events.push('getter'); return true; } });\nexport function factory() { const state = new Map(); return { get size() { return state.size; }, label() { return readLater().name; } }; }\n";
const OPAQUE: &str = "globalThis.runtimeSettings = { events: [], get state() { this.events.push('capture'); return { value: 'ready', child: new Map() }; } };\n";
const OPAQUE_ARRAY_CHILD: &str = "globalThis.runtimeSettings = { events: [], get state() { this.events.push('capture'); return { child: Array.prototype }; } };\n";
const PROVIDER_CHUNKS: &[(&str, &str)] = &[("static/peer", PROVIDER)];
// The raw fixture entry is `static/app.js`; the emitted entry is
// `static/app/entry.js`. Both resolve their relative `./opaque.js` import.
const OPAQUE_FILES: &[(&str, &str)] = &[
    ("static/opaque.js", OPAQUE),
    ("static/app/opaque.js", OPAQUE),
];

fn input_for(source: &str, declaration: &str) -> ValueInputContract {
    ValueInputContract {
        source_match: source_match_selector(declaration.trim(), &["captured"]),
        value: CapturedValueContract {
            kind: CapturedValueKind::OrdinaryObject,
        },
        audited_source_sha256: source_sha256(source),
        expected_export: None,
        note: Some("Neutral fixture audits this captured object.".to_string()),
    }
}

fn captured_input(source: &str) -> ValueInputContract {
    let declaration = source
        .lines()
        .find(|line| line.contains("captured = globalThis.runtimeSettings.state;"))
        .expect("fixture includes the selected capture declaration");
    input_for(source, declaration)
}

fn fixture_opts(inputs: Vec<ValueInputContract>) -> FixtureOpts<'static> {
    let source = "import './opaque.js';\nimport { factory } from './peer.js';\nexport function readLater() { return Later; }\nconst queue = factory();\nclass Later {}\nclass Store { entries = new Set(); }\nconst store = new Store();\nclass PlainStore { ready = 0; }\nconst plainStore = new PlainStore();\nconst localMap = new Map();\nconst copied = [...[1, 2]];\nconsole.log(queue.size, queue.label(), localMap.size, copied.length, globalThis.runtimeSettings.events.join(','));\nexport { queue, Later };\n";
    let opts = FixtureOpts::new(
        source,
        vec![
            logical_module("queue", &binding_members(["queue", "readLater"])),
            logical_module("later", &[Member::new("Later")]),
        ],
    )
    .with_import_order(&["queue", "later", "residual"])
    .with_extra_chunks(PROVIDER_CHUNKS)
    .with_extra_files(OPAQUE_FILES);
    if inputs.is_empty() {
        opts
    } else {
        opts.with_value_inputs("static/peer", inputs)
    }
}

fn input_refs(value: &Value) -> bool {
    value.as_array().is_some_and(|refs| {
        refs.iter().any(|reference| {
            reference["defining_chunk"] == "static/peer" && reference["input_index"] == 0
        })
    })
}

fn run_array_descendant_mutation(flow_source: &str) -> Fixture {
    let provider = format!(
        "import {{ readLater }} from './app.js';\nvar captured = globalThis.runtimeSettings.state;\nfunction get(key) {{ return captured[key]; }}\n{flow_source}\nreceiver[Symbol.iterator] = function evil() {{ return 0; }};\nexport function factory() {{ const state = new Map(); return {{ get size() {{ return state.size; }}, label() {{ return readLater().name; }} }}; }}\n"
    );
    let chunks = [("static/peer", provider.as_str())];
    let opaque_files = [
        ("static/opaque.js", OPAQUE_ARRAY_CHILD),
        ("static/app/opaque.js", OPAQUE_ARRAY_CHILD),
    ];
    run_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { factory } from './peer.js';\nexport function readLater() { return Later; }\nconst queue = factory();\nclass Later {}\nconst copied = [...[1, 2]];\nconsole.log(queue.size, queue.label(), copied.length);\nexport { queue, Later };\n",
            vec![
                logical_module("queue", &binding_members(["queue", "readLater"])),
                logical_module("later", &[Member::new("Later")]),
            ],
        )
        .with_import_order(&["queue", "later", "residual"])
        .with_extra_chunks(&chunks)
        .with_extra_files(&opaque_files)
        .with_value_inputs("static/peer", vec![captured_input(&provider)]),
    )
}

#[test]
fn unmaterialized_provider_value_input_restores_only_the_captured_receiver() {
    expect_atomic_conflict_rejection(fixture_opts(Vec::new()), &["queue", "later"], &[]);

    let fixture = run_fixture_with_graphs(fixture_opts(vec![captured_input(PROVIDER)]));
    assert_preserved_entry_output(&fixture, "0 Later 0 2 capture,getter\n");

    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    let witness = program_graph["native_integrity_witnesses"]
        .as_array()
        .unwrap()
        .iter()
        .find(|witness| {
            witness["chunk_id"] == "static/peer"
                && witness["operation"] == "mutation_call"
                && input_refs(&witness["value_input_refs"])
        })
        .expect("direct ordinary receiver refinement remains in census evidence");
    assert_eq!(
        witness["receiver_roots"],
        serde_json::json!(["unknown_global_value"])
    );
    assert!(witness["affected_roots"].as_array().unwrap().is_empty());
    assert_eq!(
        witness["value_input_evidence"][0]["selected_binding"],
        "captured"
    );
    assert_eq!(
        witness["value_input_evidence"][0]["source_path"],
        "static/peer.js"
    );
    let parser_input_file = witness["value_input_evidence"][0]["parser_input_file"]
        .as_str()
        .expect("parser input provenance path");
    assert!(std::path::Path::new(parser_input_file).is_absolute());
    assert!(parser_input_file.ends_with("/static/peer.js"));
    assert!(
        witness["value_input_evidence"][0]["spec_location"]
            .as_str()
            .is_some_and(|path| path.ends_with(
                "/transform_spec.yaml:chunk_analysis_options.static/peer.value_inputs[0]"
            ))
    );

    let array_guard_use = graph["nodes"].as_array().unwrap().iter().any(|node| {
        node["synchronous_execution"]["native_integrity_uses"]
            .as_array()
            .is_some_and(|uses| {
                uses.iter().any(|usage| {
                    usage["guard"] == "array_intrinsics" && input_refs(&usage["value_input_refs"])
                })
            })
    });
    assert!(
        array_guard_use,
        "native guard must report its author-conditioned input: {graph}"
    );

    let source_units = graph["nodes"]
        .as_array()
        .expect("dependency graph source units");
    let store_construction = source_units
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|bindings| {
                    bindings.iter().any(|binding| binding["binding"] == "store")
                })
        })
        .expect("the native-backed local class construction source unit");
    let heap_uses = store_construction["heap_native_integrity_uses"]
        .as_array()
        .expect("heap proof dependencies should be reported on the construction source unit");
    assert_eq!(heap_uses.len(), 1, "{graph}");
    assert_eq!(heap_uses[0]["guard"], "local_class_construction");
    assert!(input_refs(&heap_uses[0]["value_input_refs"]), "{graph}");

    let plain_store_construction = source_units
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|bindings| {
                    bindings
                        .iter()
                        .any(|binding| binding["binding"] == "plainStore")
                })
        })
        .expect("the source-only local class construction source unit");
    assert!(
        plain_store_construction["heap_native_integrity_uses"].is_null(),
        "a configured input unused by this source-only proof must not be reported: {graph}"
    );

    let native_call_use = graph["nodes"].as_array().unwrap().iter().any(|node| {
        node["synchronous_execution"]["native_integrity_uses"]
            .as_array()
            .is_some_and(|uses| {
                uses.iter().any(|usage| {
                    usage["guard"] == "native_call_identity"
                        && input_refs(&usage["value_input_refs"])
                })
            })
    });
    assert!(
        native_call_use,
        "successful native-call identity must report its author-conditioned input: {graph}"
    );

    let record_use = graph["nodes"].as_array().unwrap().iter().any(|node| {
        node["synchronous_execution"]["returned_record_uses"]
            .as_array()
            .is_some_and(|uses| {
                uses.iter()
                    .any(|usage| input_refs(&usage["native_integrity_value_inputs"]))
            })
    });
    assert!(
        record_use,
        "imported returned-record use must retain input provenance: {graph}"
    );
}

#[test]
fn captured_primitive_predicate_return_preserves_cli_runtime() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport function isReady() { if (captured.ready) return false; return true; }\n";
    let chunks = [("static/peer", provider)];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { isReady } from './peer.js';\nconsole.log(isReady(), globalThis.runtimeSettings.events.join(','));\n",
            vec![],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert_preserved_entry_output(&fixture, "false capture\n");

    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && input_refs(&witness["value_input_refs"])
            }),
        "captured predicate must preserve consumed input provenance: {graph}"
    );
}

#[test]
fn captured_member_return_runs_through_the_real_cli_without_derived_writes() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nfunction key() { globalThis.runtimeSettings.events.push('key'); return 'child'; }\nfunction get(name) { return captured[name]; }\nexport function childSize() { return get(key()).size; }\nObject.assign(captured, { ready: true });\nconst alias = captured;\nObject.assign(alias, {});\nfunction unrelatedOpaque() { return ({}).child; }\nObject.assign({}, unrelatedOpaque());\n";
    let chunks = [("static/peer", provider)];
    let opaque_files = [
        (
            "static/opaque.js",
            "globalThis.runtimeSettings = { events: [], get state() { this.events.push('capture'); return { get child() { globalThis.runtimeSettings.events.push('child'); return new Map(); } }; } };\n",
        ),
        (
            "static/app/opaque.js",
            "globalThis.runtimeSettings = { events: [], get state() { this.events.push('capture'); return { get child() { globalThis.runtimeSettings.events.push('child'); return new Map(); } }; } };\n",
        ),
    ];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { childSize } from './peer.js';\nconsole.log(childSize(), globalThis.runtimeSettings.events.join(','));\n",
            vec![],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(&opaque_files)
        .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert_preserved_entry_output(&fixture, "0 capture,key,child\n");

    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && input_refs(&witness["value_input_refs"])
                    && witness["affected_roots"]
                        .as_array()
                        .is_some_and(Vec::is_empty)
            }),
        "the exact captured receiver remains refined while its returned child is read: {graph}"
    );
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && witness["source_location"]["start_line"] == 7
                    && input_refs(&witness["value_input_refs"])
                    && witness["affected_roots"]
                        .as_array()
                        .is_some_and(Vec::is_empty)
            }),
        "a stable direct alias retains ordinary input identity: {graph}"
    );
    assert!(
        !program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && witness["source_location"]["start_line"] == 9
            }),
        "an unrelated opaque return must retain the source-only call behavior: {graph}"
    );
}

#[test]
fn captured_fluent_and_derived_array_values_share_cli_analysis() {
    let provider = "const toolkit = { object(shape) { return { shape, extend(more) { return { shape: Object.assign({}, this.shape, more) }; } }; } };\nexport { toolkit as e4 };\nvar captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport function isReady() { if (captured.ready) return false; return true; }\n";
    let source = "import './opaque.js';\nimport { e4, isReady } from './peer.js';\nconst mapped = [1].map((value) => value + 1);\nconst copied = mapped.slice();\nconst base = e4.object({ value: copied[0] });\nconst schema = base.extend({ ready: true });\nconsole.log(schema.shape.value, schema.shape.ready, isReady(), globalThis.runtimeSettings.events.join(','));\nexport { schema };\n";
    let chunks = [("static/peer", provider)];
    let fluent = [ChunkExportPurityBuilder::new("static/peer")
        .with_fluent_exports(&["e4"])
        .build()];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(source, vec![])
            .with_import_order(&["residual"])
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES)
            .with_chunk_export_purity(&fluent)
            .with_value_inputs(
                "static/peer",
                vec![input_for(
                    provider,
                    "var captured = globalThis.runtimeSettings.state;",
                )],
            ),
    );
    assert_preserved_entry_output(&fixture, "2 true false capture\n");

    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    let schema = graph["nodes"]
        .as_array()
        .unwrap()
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|bindings| {
                    bindings
                        .iter()
                        .any(|binding| binding["binding"] == "schema")
                })
        })
        .expect("schema source-unit node");
    assert_eq!(schema["purity"]["kind"], "pure", "{schema}");
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .is_some_and(|witnesses| {
                witnesses.iter().any(|witness| {
                    witness["chunk_id"] == "static/peer"
                        && witness["operation"] == "mutation_call"
                        && input_refs(&witness["value_input_refs"])
                })
            }),
        "captured value input must retain provenance in native-call evidence: {graph}"
    );
}

#[test]
fn fresh_graph_does_not_hide_stale_source_pin_or_wrong_export() {
    let input = captured_input(PROVIDER);
    let mut stale = input.clone();
    stale.audited_source_sha256 = "0".repeat(64);
    expect_rejection_containing_all(
        fixture_opts(vec![stale]),
        &["stale audited_source_sha256", "static/peer"],
    );

    let mut wrong_export = input;
    wrong_export.expected_export = Some("factory".to_string());
    expect_rejection_containing_all(
        fixture_opts(vec![wrong_export]),
        &["expected_export", "captured"],
    );

    let mut wrong_claim = captured_input(PROVIDER);
    wrong_claim.source_match = serde_yaml::from_str(
        "match: 'var captured = globalThis.runtimeSettings.state;'\nbindings: [different]\n",
    )
    .expect("valid but wrong placeholder claim");
    expect_rejection_containing_all(
        fixture_opts(vec![wrong_claim]),
        &["neither declared nor used"],
    );

    let missing_provider = FixtureOpts::new("console.log('ready');\n", vec![])
        .with_extra_chunks(PROVIDER_CHUNKS)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/missing", vec![captured_input(PROVIDER)]);
    expect_rejection_containing_all(missing_provider, &["names no loaded provider chunk"]);

    let out_of_closure = FixtureOpts::new("console.log('ready');\n", vec![])
        .with_extra_chunks(PROVIDER_CHUNKS)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(PROVIDER)]);
    expect_rejection_containing_all(
        out_of_closure,
        &["provider is outside the existing analyzed import closure"],
    );

    let mut multiple_bindings = captured_input(PROVIDER);
    multiple_bindings.source_match = serde_yaml::from_str(
        "match: 'var captured = globalThis.runtimeSettings.state;'\nbindings: [captured, other]\n",
    )
    .expect("valid source match with an unsupported multi-binding claim");
    expect_rejection_containing_all(
        fixture_opts(vec![multiple_bindings]),
        &["must select exactly one declared binding"],
    );
}

#[test]
fn recognized_native_and_any_rebinding_reject_the_value_input() {
    let native = "const captured = globalThis.Map;\nObject.assign(captured, {});\n";
    for (source, selector, expected) in [
        (
            native,
            "const captured = globalThis.Map;",
            "recognized native/global identity",
        ),
        (
            "let captured = globalThis.runtimeSettings.state;\ncaptured ||= {};\nObject.assign(captured, {});\n",
            "let captured = globalThis.runtimeSettings.state;",
            "possible reassignment",
        ),
        (
            "let captured = globalThis.runtimeSettings.state;\nfunction reset() { captured++; }\nObject.assign(captured, {});\n",
            "let captured = globalThis.runtimeSettings.state;",
            "possible reassignment",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nvar captured = globalThis.runtimeSettings.otherState;\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "repeated or pattern declaration sites",
        ),
        (
            "let captured = globalThis.runtimeSettings.state;\n({ captured } = { captured: {} });\nObject.assign(captured, {});\n",
            "let captured = globalThis.runtimeSettings.state;",
            "possible reassignment",
        ),
        (
            "let captured = globalThis.runtimeSettings.state;\nfor (captured of []) {}\nObject.assign(captured, {});\n",
            "let captured = globalThis.runtimeSettings.state;",
            "possible reassignment",
        ),
        (
            "let captured = globalThis.runtimeSettings.state;\nfunction reset() { eval('captured = {}'); }\nObject.assign(captured, {});\n",
            "let captured = globalThis.runtimeSettings.state;",
            "dynamic-scope contamination",
        ),
        (
            "const captured = new Proxy({}, {});\nObject.assign(captured, {});\n",
            "const captured = new Proxy({}, {});",
            "unsupported initializer category",
        ),
        (
            "const captured = 1;\nObject.assign(captured, {});\n",
            "const captured = 1;",
            "unsupported initializer category",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, {});\n",
            "Object.assign(captured, {});",
            "must be declared by its pattern",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nfunction getUnknown() { return captured?.run?.(); }\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "capturing synchronous return path is unsupported, unresolved, or opaque",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nfunction getMaybe(value) { if (captured.ready) return value; return captured.child; }\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "capturing synchronous return path is unsupported, unresolved, or opaque",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nfunction recurse() { return recurse(); }\nfunction getMaybe() { if (captured.ready) return captured.child; return recurse(); }\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "capturing synchronous return path is unsupported, unresolved, or opaque",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nasync function getAsync() { return captured.ready ? false : true; }\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "capturing synchronous return path is unsupported, unresolved, or opaque",
        ),
        (
            "var captured = globalThis.runtimeSettings.state;\nfunction* getGenerator() { yield captured.child; return false; }\nObject.assign(captured, {});\n",
            "var captured = globalThis.runtimeSettings.state;",
            "capturing synchronous return path is unsupported, unresolved, or opaque",
        ),
    ] {
        let chunks = [("static/peer", source)];
        let mut opts = FixtureOpts::new("import './peer.js';\nconsole.log(1);\n", vec![])
            .with_extra_chunks(&chunks);
        let input = input_for(source, selector);
        opts = opts.with_value_inputs("static/peer", vec![input]);
        expect_rejection_containing_all(opts, &[expected]);
    }
}

#[test]
fn mixed_primitive_and_recursive_return_producers_do_not_close_the_capture_flow() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nfunction recurse() { return recurse(); }\nfunction get() { void captured; let result = false; if (globalThis.runtimeSettings.branch) result = recurse(); return result; }\nObject.assign(captured, {});\n";
    let chunks = [("static/peer", provider)];
    let rejected = run_rejection_fixture(
        FixtureOpts::new(
            "import './opaque.js';\nimport './peer.js';\nconsole.log('ready');\n",
            vec![],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert!(
        rejected
            .stderr
            .contains("capturing synchronous return path is unsupported, unresolved, or opaque"),
        "the unresolved recursive producer must not be hidden by the primitive producer: {}",
        rejected.stderr
    );
}

#[test]
fn unrelated_object_literal_native_fields_do_not_create_no_input_aliases() {
    let fixture = run_fixture_with_graphs(FixtureOpts::new(
        "const receiver = { child: Array.prototype };\nreceiver[Symbol.iterator] = function evil() { return 0; };\nconsole.log('ready');\n",
        vec![],
    ).with_import_order(&["residual"]));
    assert_preserved_entry_output(&fixture, "ready\n");

    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    let invented_native_alias = program_graph["native_integrity_witnesses"]
        .as_array()
        .is_some_and(|witnesses| {
            witnesses.iter().any(|witness| {
                witness["operation"] == "property_assignment"
                    && witness["source_location"]["start_line"] == 2
                    && witness["receiver_roots"] == serde_json::json!(["unknown_global_value"])
            })
        });
    assert!(
        !invented_native_alias,
        "an intrinsic-valued field does not make its fresh container a native alias: {graph}"
    );
}

#[test]
fn returned_descendant_alias_wrapper_and_container_keep_array_iterator_barriers() {
    for flow_source in [
        "function getChild() { return captured.child; }\nconst receiver = getChild();",
        "function getChild() { return captured.child; }\nconst child = getChild();\nconst receiver = child;",
        "function wrap(param) { const result = get(param); return result; }\nconst receiver = wrap('child');",
        "const holder = { state: captured };\nconst receiver = holder.state.child;",
        "const holder = { child: get('child') };\nconst receiver = holder.child;",
        "function wrap() { return { child: get('child') }; }\nconst receiver = wrap().child;",
        "function makeReader() { return function readChild() { return captured.child; }; }\nconst reader = makeReader();\nconst receiver = reader();",
    ] {
        // A `[Symbol.iterator]` write cannot reach the `%Map%` slot, so
        // `queue` still splits from `later`; the barrier lands on the spread.
        let fixture = run_array_descendant_mutation(flow_source);
        let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
        let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
        assert!(
            program_graph["native_integrity_witnesses"]
                .as_array()
                .unwrap()
                .iter()
                .any(|witness| {
                    witness["chunk_id"] == "static/peer"
                        && witness["operation"] == "property_assignment"
                        && witness["receiver_roots"] == serde_json::json!(["unknown_global_value"])
                        && witness["affected_roots"] == serde_json::json!(["global_object"])
                        && input_refs(&witness["value_input_refs"])
                }),
            "descendant mutation must retain its captured-value provenance and unknown-global barrier for {flow_source}: {graph}"
        );
        let copied = graph["nodes"].as_array().unwrap().iter().find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|bindings| {
                    bindings
                        .iter()
                        .any(|binding| binding["binding"] == "copied")
                })
        });
        assert!(
            copied.is_some_and(|node| {
                node["synchronous_execution"]["native_integrity_checks"]
                    .as_array()
                    .is_some_and(|checks| {
                        checks.iter().any(|check| {
                            check["guard"] == "array_intrinsics"
                                && check["affected_roots"].as_array().is_some_and(|roots| {
                                    roots.iter().any(|root| root == "global_object")
                                })
                        })
                    })
            }),
            "the Array iterator guard must observe the retained descendant barrier for {flow_source}: {graph}"
        );
    }
}

#[test]
fn arbitrary_member_projection_does_not_borrow_capture_or_fresh_object_safety() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.prototype.child = Array.prototype;\nfunction get() { void captured; return ({}).child; }\nconst receiver = get();\nreceiver[Symbol.iterator] = function evil() { return 0; };\n";
    let chunks = [("static/peer", provider)];
    let rejected = run_rejection_fixture(
        FixtureOpts::new(
            "import './opaque.js';\nimport './peer.js';\nconsole.log('ready');\n",
            vec![],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert!(
        rejected
            .stderr
            .contains("capturing synchronous return path is unsupported, unresolved, or opaque"),
        "the capture must be rejected because this member projection is unproven: {}",
        rejected.stderr
    );
}

#[test]
fn descendants_and_early_alias_observations_keep_unknown_global_barriers() {
    let descendant = "import { readLater } from './app.js';\nvar captured = globalThis.runtimeSettings.state;\nObject.assign(captured.child, {});\nfunction getCaptured() { return captured; }\nObject.assign(getCaptured(), {});\nexport function factory() { const state = new Map(); return { get size() { return state.size; }, label() { return readLater().name; } }; }\n";
    let chunks = [("static/peer", descendant)];
    let input = captured_input(descendant);
    let rejected = run_rejection_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { factory } from './peer.js';\nexport function readLater() { return Later; }\nconst queue = factory();\nclass Later {}\nconsole.log(queue.size, queue.label(), Later.name);\nexport { queue, Later };\n",
            vec![
                logical_module("queue", &binding_members(["queue", "readLater"])),
                logical_module("later", &[Member::new("Later")]),
            ],
        )
        .with_import_order(&["queue", "later"])
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![input]),
    );
    assert!(rejected.atomic_group_conflicts().iter().any(|conflict| {
        let claims = conflict["claims"].as_array().expect("conflict claims");
        ["queue", "later"].iter().all(|module| {
            claims
                .iter()
                .any(|claim| claim["module"].as_str() == Some(*module))
        })
    }));
    let graph = serde_json::to_value(rejected.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(rejected.program_graph()).unwrap();
    let retained_barriers = program_graph["native_integrity_witnesses"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|witness| {
            witness["chunk_id"] == "static/peer"
                && witness["operation"] == "mutation_call"
                && witness["receiver_roots"] == serde_json::json!(["unknown_global_value"])
                && witness["affected_roots"] == serde_json::json!(["global_object"])
                && input_refs(&witness["value_input_refs"])
        })
        .count();
    assert!(
        retained_barriers >= 2,
        "member and direct-return call descendants must retain unknown-global barriers: {graph}"
    );
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && witness["receiver_roots"] == serde_json::json!(["unknown_global_value"])
                    && witness["affected_roots"] == serde_json::json!(["global_object"])
                    && input_refs(&witness["value_input_refs"])
            }),
        "a descendant receiver must retain its unknown-global guard: {graph}"
    );

    let before_init = "import { readLater } from './app.js';\nconst alias = captured;\nconst captured = globalThis.runtimeSettings.state;\nObject.assign(alias, {});\nexport function factory() { const state = new Map(); return { get size() { return state.size; }, label() { return readLater().name; } }; }\n";
    let chunks = [("static/peer", before_init)];
    let input = captured_input(before_init);
    let rejected = run_rejection_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { factory } from './peer.js';\nexport function readLater() { return Later; }\nconst queue = factory();\nclass Later {}\nconsole.log(queue.size, queue.label(), Later.name);\nexport { queue, Later };\n",
            vec![
                logical_module("queue", &[Member::new("queue")]),
                logical_module("later", &[Member::new("Later")]),
            ],
        )
        .with_import_order(&["queue", "later", "residual"])
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![input]),
    );
    assert!(rejected.atomic_group_conflicts().iter().any(|conflict| {
        let claims = conflict["claims"].as_array().expect("conflict claims");
        ["queue", "later"].iter().all(|module| {
            claims
                .iter()
                .any(|claim| claim["module"].as_str() == Some(*module))
        })
    }));
    let graph = serde_json::to_value(rejected.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(rejected.program_graph()).unwrap();
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["operation"] == "mutation_call"
                    && witness["receiver_roots"] == serde_json::json!(["unknown_global_value"])
                    && witness["affected_roots"] == serde_json::json!(["global_object"])
                    && witness["value_input_refs"]
                        .as_array()
                        .is_none_or(Vec::is_empty)
            }),
        "a pre-initialization alias must keep its prior unknown receiver: {graph}"
    );
}

#[test]
fn native_constructor_instance_does_not_inherit_constructor_root() {
    let instance = [(
        "static/peer",
        "const instance = new Map();\nObject.assign(instance, {});\n",
    )];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new("import './peer.js';\nconsole.log('ready');\n", vec![])
            .with_extra_chunks(&instance),
    );
    assert_preserved_entry_output(&fixture, "ready\n");

    let program_graph = serde_json::to_value(fixture.program_graph()).unwrap();
    assert!(
        !program_graph["native_integrity_witnesses"]
            .as_array()
            .cloned()
            .unwrap_or_default()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/peer"
                    && witness["affected_roots"]
                        .as_array()
                        .is_some_and(|roots| roots.iter().any(|root| root == "map"))
            })
    );
}

#[test]
fn actual_native_mutation_in_another_chunk_still_blocks_map_capability() {
    let mutation = "Map = class extends Map {};\n";
    let chunks = [
        ("static/peer", PROVIDER),
        ("static/native-mutation", mutation),
    ];
    let rejected = run_rejection_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport './native-mutation.js';\nimport { factory } from './peer.js';\nexport function readLater() { return Later; }\nconst queue = factory();\nclass Later {}\nconsole.log(queue.size, queue.label().name);\nexport { queue, Later };\n",
            vec![
                logical_module("queue", &binding_members(["queue", "readLater"])),
                logical_module("later", &[Member::new("Later")]),
            ],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(PROVIDER)]),
    );
    assert!(rejected.atomic_group_conflicts().iter().any(|conflict| {
        let claims = conflict["claims"].as_array().expect("conflict claims");
        ["queue", "later"].iter().all(|module| {
            claims
                .iter()
                .any(|claim| claim["module"].as_str() == Some(*module))
        })
    }));
    let graph = serde_json::to_value(rejected.dependency_graph()).unwrap();
    let program_graph = serde_json::to_value(rejected.program_graph()).unwrap();
    assert!(
        program_graph["native_integrity_witnesses"]
            .as_array()
            .unwrap()
            .iter()
            .any(|witness| {
                witness["chunk_id"] == "static/native-mutation"
                    && witness["affected_roots"]
                        .as_array()
                        .is_some_and(|roots| roots.iter().any(|root| root == "map"))
            }),
        "an actual Map binding write must retain its census barrier: {graph}"
    );
}

#[test]
fn prototype_absence_keeps_captured_census_provenance() {
    let provider = "var captured = globalThis.runtimeSettings.state;\ncaptured.marker = 1;\nexport const marker = 1;\n";
    let source = "import './opaque.js';\nimport { marker } from './peer.js';\nclass Box { constructor(config) { this.value = config.value ?? 3; } }\nconst result = new Box({});\nconsole.log(result.value, marker);\n";
    let chunks = [("static/peer", provider)];
    let inputs = vec![captured_input(provider)];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(source, vec![])
            .with_import_order(&["residual"])
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES)
            .with_value_inputs("static/peer", inputs),
    );
    assert_preserved_entry_output(&fixture, "3 1\n");
    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let result = graph["nodes"]
        .as_array()
        .unwrap()
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|names| names.iter().any(|name| name["binding"] == "result"))
        })
        .expect("result node");
    assert!(
        result["synchronous_execution"]["native_prototype_property_checks"]
            .as_array()
            .is_some_and(|checks| checks.iter().any(|check| check["intact"] == true)),
        "{result}"
    );
    assert!(
        result["synchronous_execution"]["native_integrity_uses"]
            .as_array()
            .is_some_and(|uses| uses
                .iter()
                .any(|usage| usage["guard"] == "ordinary_object_prototype"
                    && input_refs(&usage["value_input_refs"]))),
        "{result}"
    );
}

#[test]
fn checked_record_factory_purity_keeps_captured_prototype_census_dependencies() {
    // The capture audit preserves Symbol identity. Only then can the census
    // prove this prototype write disjoint from the constructor's string fields.
    let provider = "var captured = globalThis.runtimeSettings.state;\ncaptured.marker = 1;\nconst key = Symbol.for('factoryMarker');\nObject.prototype[key] = 1;\nexport const marker = 1;\n";
    let source = "import './opaque.js';\nimport { marker } from './peer.js';\nclass Holder { constructor(record) { this.record = record; this.value = record.value ?? 3; } }\nfunction create(record) { return new Holder(record); }\nconst command = create({ execute: () => later });\nconst barrier = console.log('barrier');\nconst later = 42;\nconsole.log(command.value, command.record.execute(), marker);\n";
    let chunks = [("static/peer", provider)];
    let base_opts = || {
        FixtureOpts::new(source, vec![])
            .with_import_order(&["residual"])
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES)
    };

    let fixture = run_fixture_with_graphs(
        base_opts().with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert_preserved_entry_output(&fixture, "barrier\n3 42 1\n");
    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let command = graph["nodes"]
        .as_array()
        .unwrap()
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|names| names.iter().any(|name| name["binding"] == "command"))
        })
        .expect("factory result node");
    assert_eq!(command["purity"]["kind"], "pure", "{command}");
    assert!(
        input_refs(&command["purity"]["dependencies"]["value_inputs"]),
        "the exact-call purity proof must retain its captured native premise: {command}"
    );
    assert_eq!(
        command["synchronous_execution"]["complete"], true,
        "{command}"
    );
    assert!(
        command["synchronous_execution"]["native_prototype_property_checks"]
            .as_array()
            .is_some_and(|checks| checks
                .iter()
                .any(|check| { check["property"] == "value" && check["intact"] == true })),
        "the missing constructor input property must consume prototype absence evidence: {command}"
    );
    assert!(
        command["synchronous_execution"]["native_integrity_uses"]
            .as_array()
            .is_some_and(|uses| uses.iter().any(|usage| {
                usage["guard"] == "ordinary_object_prototype"
                    && input_refs(&usage["value_input_refs"])
            })),
        "the source-only constructor proof consumes the same census refinement: {command}"
    );
    assert!(
        command["synchronous_execution"]["local_record_factory_uses"]
            .as_array()
            .is_none_or(Vec::is_empty),
        "this path is proved from source and native census evidence, not an annotation: {command}"
    );

    let control = run_fixture_with_graphs(base_opts());
    assert_preserved_entry_output(&control, "barrier\n3 42 1\n");
    let control_graph = serde_json::to_value(control.dependency_graph()).unwrap();
    let control_command = control_graph["nodes"]
        .as_array()
        .unwrap()
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|names| names.iter().any(|name| name["binding"] == "command"))
        })
        .expect("control factory result node");
    assert_eq!(
        control_command["purity"]["kind"], "not_pure",
        "{control_command}"
    );
    assert!(
        control_command["purity"]["dependencies"].is_null(),
        "without the selected capture input, the call stays conservative: {control_command}"
    );
}

#[test]
fn recursive_imported_purity_retains_evidence_with_fresh_and_saved_analysis() {
    use debundle_e2e_support::saved_analysis::{assert_same_invocation_trees, staged};

    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport function first(stop) { return stop ? null : second(true); }\nexport function second(stop) { const collection = new Set(['ready']); return stop ? collection : first(true); }\n";
    let source = "import './opaque.js';\nimport { first } from './peer.js';\nconst result = first(false);\nconsole.log(result.size);\nexport { result };\n";
    let chunks = [("static/peer", provider)];
    let opts = || {
        FixtureOpts::new(
            source,
            vec![logical_module("result", &[Member::new("result")])],
        )
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(provider)])
    };
    let (staged, _fixture) = staged(opts());
    assert_node_output(&staged.root().join("snapshot/static/app.js"), "1\n", "");
    let direct = staged.run(&[]);
    let saved = staged.run_saved(&[]);
    for invocation in [&direct, &saved] {
        assert!(
            invocation.result.status.success(),
            "{}",
            invocation.result.stderr
        );
        invocation.install_runtime_files(OPAQUE_FILES);
        assert_node_output(
            &invocation.output_root().join("app/static/app/entry.js"),
            "1\n",
            "",
        );
        let graph: Value = read_gzip_json(
            &invocation
                .output_root()
                .join("reports/tree/static/app/dependency_graph.json.gz"),
        );
        let result = graph["nodes"]
            .as_array()
            .unwrap()
            .iter()
            .find(|node| {
                node["declared_bindings"]
                    .as_array()
                    .is_some_and(|names| names.iter().any(|name| name["binding"] == "result"))
            })
            .expect("result declaration");
        assert_eq!(result["purity"]["kind"], "pure", "{result}");
        assert!(
            input_refs(&result["purity"]["dependencies"]["value_inputs"]),
            "the recursive call proof must keep the provider's captured census premise: {result}"
        );
    }
    assert_same_invocation_trees(&direct, &saved);
}

#[test]
fn primitive_set_split_keeps_the_same_input_in_purity_and_callback_timing() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport const ready = true;\n";
    let source = "import './opaque.js';\nimport { ready } from './peer.js';\nglobalThis.saved = () => later;\nconst unique = new Set(['a', 'b']);\nconst later = 42;\nconsole.log(ready, unique.size, globalThis.saved());\n";
    let chunks = [("static/peer", provider)];
    let modules = || {
        vec![
            logical_module_with_anon(
                "collection",
                &[Member::new("unique")],
                &["globalThis.saved = () => later;"],
            ),
            logical_module("value", &[Member::new("later")]),
        ]
    };
    expect_atomic_conflict_rejection(
        FixtureOpts::new(source, modules())
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES),
        &["collection", "value"],
        &[],
    );
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(source, modules())
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES)
            .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert_preserved_entry_output(&fixture, "true 2 42\n");
    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let unique = graph["nodes"]
        .as_array()
        .unwrap()
        .iter()
        .find(|node| {
            node["declared_bindings"]
                .as_array()
                .is_some_and(|names| names.iter().any(|name| name["binding"] == "unique"))
        })
        .expect("Set construction node");
    assert_eq!(unique["purity"]["kind"], "pure", "{unique}");
    assert!(
        input_refs(&unique["purity"]["dependencies"]["value_inputs"]),
        "{unique}"
    );
    assert_eq!(
        unique["synchronous_execution"]["complete"], true,
        "{unique}"
    );
    assert!(
        unique["synchronous_execution"]["native_integrity_uses"]
            .as_array()
            .is_some_and(|uses| uses
                .iter()
                .any(|usage| usage["guard"] == "set_iterable"
                    && input_refs(&usage["value_input_refs"]))),
        "{unique}"
    );
}

#[test]
fn captured_input_cannot_override_a_set_replacement_that_calls_a_later_callback() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport const ready = true;\n";
    let replacement = "globalThis.Set = function () { try { globalThis.saved(); return { observed: 'ready' }; } catch (error) { return { observed: error.name }; } };";
    let source = format!(
        "import './opaque.js';\nimport {{ ready }} from './peer.js';\nglobalThis.saved = () => later;\n{replacement}\nconst unique = new Set(['a', 'b']);\nconst later = 42;\nconsole.log(ready, unique.observed);\n"
    );
    let chunks = [("static/peer", provider)];
    let opts = |modules, import_order: &[&str]| {
        FixtureOpts::new(&source, modules)
            .with_import_order(import_order)
            .with_extra_chunks(&chunks)
            .with_extra_files(OPAQUE_FILES)
            .with_value_inputs("static/peer", vec![captured_input(provider)])
    };
    let fixture = run_fixture(opts(vec![], &["residual"]));
    assert_preserved_entry_output(&fixture, "true ReferenceError\n");
    expect_atomic_conflict_rejection(
        opts(
            vec![
                logical_module_with_anon(
                    "collection",
                    &[Member::new("unique")],
                    &["globalThis.saved = () => later;", replacement],
                ),
                logical_module("value", &[Member::new("later")]),
            ],
            &["collection", "value"],
        ),
        &["collection", "value"],
        &[],
    );
}

#[test]
fn inferred_pure_imports_keep_captured_inputs_through_two_modules() {
    let provider = "var captured = globalThis.runtimeSettings.state;\nObject.assign(captured, { ready: true });\nexport function make() { return new Set(['ready']); }\n";
    let middle = "import { make } from './peer.js';\nexport function forward() { return make(); }\nexport function unrelated() { return 7; }\n";
    let chunks = [("static/peer", provider), ("static/middle", middle)];
    let fixture = run_fixture_with_graphs(
        FixtureOpts::new(
            "import './opaque.js';\nimport { forward, unrelated } from './middle.js';\nconst collection = forward();\nconst number = unrelated();\nconsole.log(collection.size, number);\n",
            vec![],
        ).with_import_order(&["residual"])
        .with_extra_chunks(&chunks)
        .with_extra_files(OPAQUE_FILES)
        .with_value_inputs("static/peer", vec![captured_input(provider)]),
    );
    assert_preserved_entry_output(&fixture, "1 7\n");
    let graph = serde_json::to_value(fixture.dependency_graph()).unwrap();
    let nodes = graph["nodes"].as_array().unwrap();
    let node_for = |binding| {
        nodes
            .iter()
            .find(|node| {
                node["declared_bindings"]
                    .as_array()
                    .is_some_and(|names| names.iter().any(|name| name["binding"] == binding))
            })
            .expect("source unit for inferred import call")
    };
    let collection = node_for("collection");
    assert_eq!(collection["purity"]["kind"], "pure", "{collection}");
    assert!(
        input_refs(&collection["purity"]["dependencies"]["value_inputs"]),
        "the actual import fixpoint must preserve the provider's required input: {collection}"
    );
    let unrelated = node_for("number");
    assert_eq!(unrelated["purity"]["kind"], "pure", "{unrelated}");
    assert!(unrelated["purity"]["dependencies"].is_null(), "{unrelated}");
}

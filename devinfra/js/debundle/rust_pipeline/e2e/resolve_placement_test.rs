//! A resolved selector assignment is input to a checker, not its verdict.
use debundle_e2e_support::saved_analysis::{command, command_with, rejected_split};
use debundle_e2e_support::*;
use serde_json::{Value, json};
use std::fs;
use std::io::Write;
use std::path::Path;
use std::process::Command;

fn path_arg(path: &Path) -> &str {
    path.to_str().unwrap()
}

#[test]
fn tree_placement_needs_no_output_root_for_single_or_batch() {
    let fixture = write_tree_fixture(&TreeFixture {
        chunks: &[("main", "const value = 7;"), ("other", "const second = 9;")],
        module_roots: &[("main", "main"), ("other", "other")],
        modules: &[(
            "main/value.yaml",
            "members:\n  - selector: { binding: { name: value } }\n",
        )],
    });
    let root = fixture.root();
    let output_path = root.join("placement.json");
    let canonical_path = root.join("canonical.json");
    let fragment_path = root.join("fragment.yaml");
    let subset_path = root.join("subset.json");
    fs::write(&fragment_path, "source_matches:\n  - match: 'const second = 9;'\n    bindings: [{ local: second, name: second }]\n").unwrap();
    fs::write(
        &subset_path,
        json!({"modules":[{"chunk":"main","module":"value"},{"chunk":"other","module":"added"}]})
            .to_string(),
    )
    .unwrap();
    let input_args = tree_spec_args(root, &root.join("unused"));
    for batch in [false, true] {
        let mut baseline = None;
        for (binary, prefix) in [
            (
                debundler_path(),
                if batch {
                    vec!["spec", "resolve-placements"]
                } else {
                    vec!["spec", "resolve-placement"]
                },
            ),
            (resolver_path(), if batch { vec!["batch"] } else { vec![] }),
        ] {
            for include_root in [false, true] {
                let mut cmd = Command::new(&binary);
                cmd.args(&prefix)
                    .args(&input_args[..8])
                    .env_remove("DEBUNDLE_OUT")
                    .args(["--chunk", "main"]);
                if batch {
                    cmd.args(["--chunk", "other"])
                        .arg("--proposal-fragment")
                        .arg(format!("other::added={}", fragment_path.display()))
                        .arg("--ownership-subset")
                        .arg(&subset_path)
                        .arg("--canonical-out")
                        .arg(&canonical_path);
                }
                if include_root {
                    cmd.args(&input_args[8..]);
                }
                let _ = fs::remove_file(&output_path);
                let _ = fs::remove_file(&canonical_path);
                cmd.arg("--out").arg(&output_path);
                let result = process::debundle_output(&mut cmd).unwrap();
                process::assert_success(&result);
                let actual: Value =
                    serde_json::from_slice(&fs::read(&output_path).unwrap()).unwrap();
                if let Some(expected) = &baseline {
                    assert_eq!(&actual, expected);
                } else {
                    baseline = Some(actual);
                }
            }
        }
        let expected_unit = json!({"ordinal":0,"owner":"value","members":{"value":"value"}});
        let output = baseline.unwrap();
        assert_eq!(
            if batch {
                &output["placements"][0]["units"][0]
            } else {
                &output["units"][0]
            },
            &expected_unit
        );
        if batch {
            assert_eq!(
                output["placements"][1]["units"][0],
                json!({"ordinal":0,"owner":"added","members":{"second":"second"}})
            );
        }
        assert!(!root.join("unused").exists());
    }
}

#[test]
fn subset_projects_omitted_generated_targets_but_keeps_original_chunk_requests() {
    const ENCODE: &str = "packages/excalidraw/data/encode";
    const JSON: &str = "packages/excalidraw/data/json";
    const EMPTY: &str = "packages/excalidraw/data/empty";
    let fixture = write_tree_fixture(&TreeFixture {
        chunks: &[
            (
                "main",
                "const kept = 1; const retained = 2; const omitted = 3;",
            ),
            (
                "editor",
                "const encode = 4; const json = 5; const empty = 6;",
            ),
        ],
        module_roots: &[("main", "main"), ("editor", "editor")],
        modules: &[
            (
                "main/kept.yaml",
                r#"members:
  - selector: { binding: { name: kept } }
imports:
  - module: retained
  - module: omitted
  - chunk: editor
  - { chunk: editor, module: packages/excalidraw/data/encode }
  - { chunk: editor, module: packages/excalidraw/data/json }
  - { chunk: editor, module: packages/excalidraw/data/empty }
"#,
            ),
            (
                "main/retained.yaml",
                "members:\n  - selector: { binding: { name: retained } }\n",
            ),
            (
                "main/omitted.yaml",
                "members:\n  - selector: { binding: { name: omitted } }\n",
            ),
            (
                "editor/packages/excalidraw/data/encode.yaml",
                "members:\n  - selector: { binding: { name: encode } }\n",
            ),
            (
                "editor/packages/excalidraw/data/json.yaml",
                "members:\n  - selector: { binding: { name: json } }\n",
            ),
            (
                "editor/packages/excalidraw/data/empty.yaml",
                "members:\n  - selector: { binding: { name: empty } }\n",
            ),
        ],
    });
    let root = fixture.root();
    let config = root.join("spec_config.yaml");
    fs::OpenOptions::new()
        .append(true)
        .open(&config)
        .unwrap()
        .write_all(
            b"chunk_imports:\n  main:\n    - chunk: editor\n    - { chunk: editor, module: packages/excalidraw/data/encode }\n    - { chunk: editor, module: packages/excalidraw/data/json }\n    - { chunk: editor, module: packages/excalidraw/data/empty }\n",
        )
        .unwrap();

    let subset = root.join("subset.json");
    let selected_path = root.join("selected.json");
    let canonical_path = root.join("canonical.json");
    fs::write(
        &subset,
        json!({"modules":[
            {"chunk":"main","module":"kept"},
            {"chunk":"main","module":"retained"},
            {"chunk":"editor","module":JSON},
            {"chunk":"editor","module":EMPTY,"bindings":[]}
        ]})
        .to_string(),
    )
    .unwrap();
    let run = command(&[
        "spec",
        "resolve-placements",
        "--tree-config",
        path_arg(&config),
        "--tree-modules",
        path_arg(&root.join("modules")),
        "--tree-vendor-marks",
        path_arg(&root.join("vendor_marks.yaml")),
        "--tree-source-root",
        path_arg(root),
        "--chunk",
        "main",
        "--chunk",
        "editor",
        "--ownership-subset",
        path_arg(&subset),
        "--canonical-out",
        path_arg(&canonical_path),
        "--out",
        path_arg(&selected_path),
    ]);
    assert!(run.status.success(), "{}", run.stderr);
    let selected: Value = serde_json::from_slice(&fs::read(&selected_path).unwrap()).unwrap();
    let canonical: Value = serde_json::from_slice(&fs::read(&canonical_path).unwrap()).unwrap();
    let single_selected_path = root.join("selected-main.json");
    let single_canonical_path = root.join("canonical-main.json");
    let single_run = command(&[
        "spec",
        "resolve-placement",
        "--tree-config",
        path_arg(&config),
        "--tree-modules",
        path_arg(&root.join("modules")),
        "--tree-vendor-marks",
        path_arg(&root.join("vendor_marks.yaml")),
        "--tree-source-root",
        path_arg(root),
        "--chunk",
        "main",
        "--ownership-subset",
        path_arg(&subset),
        "--canonical-out",
        path_arg(&single_canonical_path),
        "--out",
        path_arg(&single_selected_path),
    ]);
    assert!(single_run.status.success(), "{}", single_run.stderr);
    let single_selected: Value =
        serde_json::from_slice(&fs::read(single_selected_path).unwrap()).unwrap();
    let single_canonical: Value =
        serde_json::from_slice(&fs::read(single_canonical_path).unwrap()).unwrap();
    let selected_main = &selected["placements"][0];
    let selected_editor = &selected["placements"][1];
    let canonical_main = &canonical["placements"][0];
    let canonical_editor = &canonical["placements"][1];

    let retained = json!({"module":"retained"});
    let bare_editor = json!({"chunk":"editor"});
    let qualified_editor_encode = json!({"chunk":"editor","module":ENCODE});
    let qualified_editor_json = json!({"chunk":"editor","module":JSON});
    let qualified_editor_empty = json!({"chunk":"editor","module":EMPTY});
    assert_eq!(
        selected_main["module_imports"]["kept"],
        json!([retained, bare_editor, qualified_editor_json])
    );
    assert_eq!(
        selected_main["chunk_imports"],
        json!([bare_editor, qualified_editor_json])
    );
    assert_eq!(selected_main["import_order"], json!(["kept", "retained"]));
    assert_eq!(selected_editor["import_order"], json!([JSON]));
    assert_eq!(
        single_selected["module_imports"]["kept"],
        selected_main["module_imports"]["kept"]
    );
    assert_eq!(
        single_selected["chunk_imports"],
        selected_main["chunk_imports"]
    );
    assert_eq!(
        single_canonical["module_imports"]["kept"],
        canonical_main["module_imports"]["kept"]
    );
    assert_eq!(
        single_canonical["chunk_imports"],
        canonical_main["chunk_imports"]
    );
    assert_eq!(
        canonical_main["module_imports"]["kept"],
        json!([
            {"module":"retained"},
            {"module":"omitted"},
            bare_editor,
            qualified_editor_encode,
            qualified_editor_json,
            qualified_editor_empty
        ])
    );
    assert_eq!(
        canonical_main["chunk_imports"],
        json!([
            bare_editor,
            qualified_editor_encode,
            qualified_editor_json,
            qualified_editor_empty
        ])
    );
    assert_eq!(
        canonical_main["import_order"],
        json!(["kept", "retained", "omitted"])
    );
    assert_eq!(
        canonical_editor["import_order"],
        json!([ENCODE, JSON, EMPTY])
    );
}

fn resolve(opts: FixtureOpts<'_>, subset: Option<Value>) -> (CommandResult, Option<Value>) {
    let fixture = write_validate_fixture_spec(opts);
    let root = fixture.workspace();
    let out = root.path().join("resolved.json");
    let subset_path = root.path().join("subset.json");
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
    if let Some(subset) = subset {
        fs::write(&subset_path, subset.to_string()).unwrap();
        args.extend(["--ownership-subset", subset_path.to_str().unwrap()]);
    }
    let cli = command(&args);
    let cli_bytes = fs::read(&out).ok();
    if cli_bytes.is_some() {
        fs::remove_file(&out).unwrap();
    }
    let run = command_with(&resolver_path(), &args[2..]);
    assert_eq!(run.status.code(), cli.status.code(), "{}", run.stderr);
    assert_eq!(fs::read(&out).ok(), cli_bytes);
    let result = out
        .exists()
        .then(|| serde_json::from_slice(&fs::read(out).unwrap()).unwrap());
    (run, result)
}

#[test]
fn unambiguous_interleaved_ownership_survives_gate_rejection() {
    run_rejection_fixture(rejected_split());
    let opts = rejected_split();
    let hash = source_sha256(opts.source);
    let (run, output) = resolve(opts, None);
    assert!(run.status.success(), "{}", run.stderr);
    assert_eq!(
        output.unwrap(),
        json!({"chunk_id":"static/app","source_sha256":hash,"import_order":["mod_a","mod_b"],"units":[
            {"ordinal":0,"owner":null},{"ordinal":1,"owner":"mod_a","members":{"A":"A"}},
            {"ordinal":2,"owner":"mod_b","members":{"B":"B"}},{"ordinal":3,"owner":"mod_a","members":{"C":"C"}},
            {"ordinal":4,"owner":null},{"ordinal":5,"owner":null}
        ]})
    );
}

#[test]
fn post_split_ordinals_preserve_destructuring_and_anonymous_claims() {
    let source =
        "const first=0, { x: left, y: right } = globalThis.point, last=2;\nconsole.log(last);\n";
    let opts = FixtureOpts::new(
        source,
        vec![
            logical_module_with_anon(
                "point",
                &[
                    Member::renamed("horizontal", "left"),
                    Member::renamed("vertical", "right"),
                ],
                &["console.log(last);"],
            ),
            logical_module("rest", &[Member::new("last")]),
        ],
    );
    let (run, output) = resolve(
        opts,
        Some(json!({"modules":[{"chunk":"static/app","module":"point"}]})),
    );
    assert!(run.status.success(), "{}", run.stderr);
    assert_eq!(
        output.unwrap(),
        json!({"chunk_id":"static/app","source_sha256":source_sha256(source),"import_order":["point"],"units":[
            {"ordinal":0,"owner":null},{"ordinal":1,"owner":"point","members":{"left":"horizontal","right":"vertical"}},
            {"ordinal":2,"owner":null},{"ordinal":3,"owner":"point"}
        ]})
    );
}

#[test]
fn even_filtered_out_selectors_must_resolve() {
    let opts = FixtureOpts::new(
        "const value = 1;",
        vec![
            logical_module("found", &[Member::new("value")]),
            logical_module("missing", &[Member::new("absent")]),
        ],
    );
    let (run, output) = resolve(
        opts,
        Some(json!({"modules":[{"chunk":"static/app","module":"found"}]})),
    );
    assert!(!run.status.success());
    assert!(run.stderr.contains("absent"), "{}", run.stderr);
    assert!(output.is_none());
}

#[test]
fn rejects_conflicting_owners_of_one_destructuring_unit_before_filtering() {
    let opts = FixtureOpts::new(
        "const { x, y } = globalThis.point;",
        vec![
            logical_module("a", &[Member::new("x")]),
            logical_module("b", &[Member::new("y")]),
        ],
    );
    let (run, output) = resolve(
        opts,
        Some(json!({"modules":[{"chunk":"static/app","module":"a"}]})),
    );
    assert!(!run.status.success());
    assert!(run.stderr.contains("inconsistent claims"), "{}", run.stderr);
    assert!(output.is_none());
}

#[test]
fn ambiguous_source_selector_fails_instead_of_picking_the_first_match() {
    let opts = FixtureOpts::new(
        "const left = () => 2; const right = () => 2;",
        vec![logical_module(
            "candidate",
            &[Member::source_alpha("two", "const chosen = () => 2;")],
        )],
    );
    let (run, output) = resolve(opts, None);
    assert!(!run.status.success());
    assert!(run.stderr.contains("two"), "{}", run.stderr);
    assert!(output.is_none());
}

/// Exercise the CLI with fragments and both output files, including refusals.
fn resolve_fragments(
    source: &str,
    additions: &[(&str, &str)],
    subset: Value,
) -> (CommandResult, Option<Value>, Option<Value>) {
    let opts = FixtureOpts::new(
        source,
        vec![logical_module("shared", &[Member::new("seed")])],
    );
    let fixture = write_validate_fixture_spec(opts);
    let workspace = fixture.workspace();
    let dir = workspace.path();
    let full = dir.join("full.json");
    let selected = dir.join("selected.json");
    let view = dir.join("view.json");
    fs::write(&view, subset.to_string()).unwrap();
    let mut fragments = vec![];
    for (i, (owner, yaml)) in additions.iter().enumerate() {
        let file = dir.join(format!("fragment{i}.yaml"));
        fs::write(&file, yaml).unwrap();
        fragments.push(format!("{owner}={}", file.display()));
    }
    let mut args = vec![
        "spec",
        "resolve-placement",
        "--spec",
        fixture.spec_path.to_str().unwrap(),
        "--chunk",
        "static/app",
        "--ownership-subset",
        view.to_str().unwrap(),
        "--canonical-out",
        full.to_str().unwrap(),
        "--out",
        selected.to_str().unwrap(),
    ];
    for fragment in &fragments {
        args.extend(["--proposal-fragment", fragment.as_str()]);
    }
    let run = command(&args);
    let read = |p| {
        fs::read(p)
            .ok()
            .map(|b| serde_json::from_slice(&b).unwrap())
    };
    (run, read(full), read(selected))
}

const EXTRA: &str = r#"source_matches:
  - match: "const local = 7;"
    bindings: [{ local: local, name: extra }]
"#;
const ARROW: &str = r#"source_matches:
  - match: "const local = () => 1;"
    bindings: [{ local: local, name: other }]
"#;

fn keep_extra() -> Value {
    json!({"modules":[{"chunk":"static/app","module":"shared","bindings":["extra"]}]})
}

#[test]
fn append_to_existing_and_new_modules_then_filter_the_joint_solve() {
    let source = "const seed = 0; const value = 7; const second = () => 1;";
    let (run, full, selected) =
        resolve_fragments(source, &[("shared", EXTRA), ("new", ARROW)], keep_extra());
    assert!(run.status.success(), "{}", run.stderr);
    let full = full.unwrap();
    let selected = selected.unwrap();
    assert_eq!(full["source_sha256"], source_sha256(source));
    assert_eq!(selected["source_sha256"], full["source_sha256"]);
    assert_eq!(
        full["units"],
        json!([
            {"ordinal":0,"owner":"shared","members":{"seed":"seed"}},
            {"ordinal":1,"owner":"shared","members":{"value":"extra"}},
            {"ordinal":2,"owner":"new","members":{"second":"other"}}
        ])
    );
    assert_eq!(
        selected["units"],
        json!([
            {"ordinal":0,"owner":null}, full["units"][1], {"ordinal":2,"owner":null}
        ])
    );
    assert_eq!(full["import_order"], json!(["shared", "new"]));
    assert_eq!(selected["import_order"], json!(["shared"]));
}

#[test]
fn a_new_fragment_owner_precedes_the_authored_owner_that_reads_it() {
    // `shared` is authored; `seed` reads `local`, which the fragment moves
    // into the new owner, so `new` must be imported first.
    let source = "const local = 7; const seed = () => local;";
    let view = json!({"modules":[
        {"chunk":"static/app","module":"shared"},
        {"chunk":"static/app","module":"new"}
    ]});
    let (run, full, selected) = resolve_fragments(source, &[("new", EXTRA)], view);
    assert!(run.status.success(), "{}", run.stderr);
    assert_eq!(full.unwrap()["import_order"], json!(["new", "shared"]));
    assert_eq!(selected.unwrap()["import_order"], json!(["new", "shared"]));
}

#[test]
fn batch_resolves_multiple_chunks_once_with_qualified_fragments_and_both_views() {
    let secondary_modules = [(
        "static/secondary",
        vec![logical_module("shared", &[Member::new("seed")])],
    )];
    let opts = FixtureOpts::new(
        "const seed = 0;",
        vec![logical_module("shared", &[Member::new("seed")])],
    )
    .with_extra_chunks(&[("static/secondary", "const seed = 9; const local = 7;")])
    .with_extra_chunk_logical_modules(&secondary_modules);
    let fixture = write_validate_fixture_spec(opts);
    let root = fixture.workspace();
    let dir = root.path();
    let fragment = dir.join("fragment.yaml");
    let subset = dir.join("subset.json");
    let selected = dir.join("selected.json");
    let canonical = dir.join("canonical.json");
    fs::write(&fragment, EXTRA).unwrap();
    fs::write(
        &subset,
        json!({"modules":[{"chunk":"static/secondary","module":"added"}]}).to_string(),
    )
    .unwrap();
    let run = command(&[
        "spec",
        "resolve-placements",
        "--spec",
        fixture.spec_path.to_str().unwrap(),
        "--chunk",
        "static/app",
        "--chunk",
        "static/secondary",
        "--proposal-fragment",
        &format!("static/secondary::added={}", fragment.display()),
        "--ownership-subset",
        subset.to_str().unwrap(),
        "--canonical-out",
        canonical.to_str().unwrap(),
        "--out",
        selected.to_str().unwrap(),
    ]);
    assert!(run.status.success(), "{}", run.stderr);
    let selected: Value = serde_json::from_slice(&fs::read(selected).unwrap()).unwrap();
    let canonical: Value = serde_json::from_slice(&fs::read(canonical).unwrap()).unwrap();
    assert_eq!(selected.as_object().unwrap().len(), 1);
    assert_eq!(canonical.as_object().unwrap().len(), 1);
    assert_eq!(
        canonical["placements"],
        json!([
            {
                "chunk_id":"static/app",
                "source_sha256":source_sha256("const seed = 0;"),
                "import_order":["shared"],
                "units":[{"ordinal":0,"owner":"shared","members":{"seed":"seed"}}]
            },
            {
                "chunk_id":"static/secondary",
                "source_sha256":source_sha256("const seed = 9; const local = 7;"),
                "import_order":["shared","added"],
                "units":[
                    {"ordinal":0,"owner":"shared","members":{"seed":"seed"}},
                    {"ordinal":1,"owner":"added","members":{"local":"extra"}}
                ]
            }
        ])
    );
    assert_eq!(
        selected["placements"],
        json!([
            {
                "chunk_id":"static/app",
                "source_sha256":source_sha256("const seed = 0;"),
                "import_order":[],
                "units":[{"ordinal":0,"owner":null}]
            },
            {
                "chunk_id":"static/secondary",
                "source_sha256":source_sha256("const seed = 9; const local = 7;"),
                "import_order":["added"],
                "units":[
                    {"ordinal":0,"owner":null},
                    {"ordinal":1,"owner":"added","members":{"local":"extra"}}
                ]
            }
        ])
    );
}

#[test]
fn ambiguous_excluded_fragment_rejects_both_outputs() {
    let (run, full, selected) = resolve_fragments(
        "const seed = 0; const value = 7; const left = () => 1; const right = () => 1;",
        &[("shared", EXTRA), ("new", ARROW)],
        keep_extra(),
    );
    assert!(!run.status.success());
    assert!(run.stderr.contains("other"), "{}", run.stderr);
    assert!(full.is_none() && selected.is_none());
}

#[test]
fn fragments_cannot_replace_metadata_duplicate_claims_or_alias_owner_paths() {
    for (fragments, expected) in [
        (
            vec![("shared", "source_matches: []\nannotations: {}")],
            "unknown field",
        ),
        (
            vec![("shared", "source_matches: []")],
            "empty selector fragment",
        ),
        (vec![("shared", EXTRA), ("shared", EXTRA)], "duplicate"),
        (vec![("/shared", EXTRA)], "canonical proposal owner"),
    ] {
        let (run, full, selected) =
            resolve_fragments("const seed = 0; const x = 7;", &fragments, keep_extra());
        assert!(!run.status.success(), "should reject {expected}");
        assert!(run.stderr.contains(expected), "{}", run.stderr);
        assert!(full.is_none() && selected.is_none());
    }
}

#[test]
fn spec_gap_report_names_reads_of_bindings_left_in_the_chunk() {
    let opts = FixtureOpts::new(
        "const a = 1; const b = a; const c = () => b;",
        vec![logical_module(
            "m",
            &[Member::new("a"), Member::renamed("tail", "c")],
        )],
    );
    let fixture = write_validate_fixture_spec(opts);
    let workspace = fixture.workspace();
    let out = workspace.path().join("resolved.json");
    let gaps = workspace.path().join("gaps.json");
    let run = command_with(
        &resolver_path(),
        &[
            "--spec",
            fixture.spec_path.to_str().unwrap(),
            "--chunk",
            "static/app",
            "--out",
            out.to_str().unwrap(),
            "--spec-gaps-out",
            gaps.to_str().unwrap(),
        ],
    );
    assert!(run.status.success(), "{}", run.stderr);
    let report: Value = serde_json::from_slice(&fs::read(gaps).unwrap()).unwrap();
    assert_eq!(
        report,
        json!({
            "counts": {"unclaimed": 1, "later": 0, "owners": 1, "sandwiched": 1},
            "chunks": [{
                "chunk_id": "static/app",
                "back_edges": [{"owner": "m", "binding": "b", "declaring_unit": 1, "status": "unclaimed", "readers": [2]}],
                "sandwiched": [{"owner": "m", "units": [1], "read_by_owner": true}],
            }],
        })
    );
}

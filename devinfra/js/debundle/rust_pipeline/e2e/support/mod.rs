//! Black-box harness for the `debundle` binary.
//!
//! Drives the CLI through a YAML spec and asserts on the emitted file
//! tree by reading files and re-running them under `node`.

mod ast_assertions;
mod case_commands;
mod failure_workspace;
mod fixture_spec;
pub use case_commands::{
    RecordedCommand, debundle_fixture_output, fixture_output, recorded_commands, replay_command,
};
pub use failure_workspace::CaseWorkspace;
pub mod process;
mod runtime;
pub mod saved_analysis;
mod serialized;
pub mod source_record_namespace;
mod tree_assertions;
mod unescaped_local_callable;
mod workspace;

pub use serialized::{run_serialized_fixture, run_serialized_rejection_fixture};
pub use tree_assertions::{assert_same_tree, read_tree};
pub use unescaped_local_callable::{
    assert_unescaped_local_callable_split, unescaped_local_callable_modules,
};
pub use workspace::{
    TreeFixture, TreeRun, TreeWorkspace, run_tree_fixture, run_tree_graph_fixture, tree_spec_args,
    write_tree_fixture,
};

pub use ast_assertions::{
    VariableDeclarationKind, VariableInitializerKind, assert_export_named_specifiers,
    assert_module_variable_declarators, parse_module,
};
use fixture_spec::build_spec;
pub use fixture_spec::{
    BindingGroup, ChunkExportPurityBuilder, FixtureOpts, LogicalModuleEntry, Member,
    OPAQUE_TRACE_CYCLE_INSTALL, OPAQUE_TRACE_CYCLE_OUTPUT, OPAQUE_TRACE_CYCLE_SOURCE,
    anonymous_source_unit, binding_members, bundled_vendor_mark, commuting_pair,
    composed_global_access_fixture, declared_source_unit, import_priority_fixture, logical_module,
    logical_module_with_anon, logical_module_with_anon_alpha, logical_module_with_anon_comment,
    logical_module_with_binding_groups, logical_module_with_comment, member_source_unit,
    mixed_selector_failure_fixture, native_operation_input, opaque_trace_cycle_fixture,
    source_match_module_yaml, source_match_selector, source_sha256, unassigned_mode_catchall_file,
    unassigned_mode_coarse_atomic_groups, unassigned_mode_inline, unassigned_mode_per_atomic_group,
};
pub use fixture_spec::{
    ChunkRenameEntry, chunk_rename, chunk_rename_with_pure_members, chunk_renames,
};
pub use runtime::{
    assert_all_emitted_js_checks, assert_compiled_bun_entry_output, assert_entry_output,
    assert_generated_module_after_entry_script, assert_module_exports, assert_node_error,
    assert_node_output, assert_preserved_entry_error, assert_preserved_entry_output,
    assert_preserved_entry_output_with_bun, list_module_exports, node_module_evaluation_order,
};

use output_layout::{APP_DIR, GATE_REJECTED_MARKER};
use runfiles::{Runfiles, rlocation};
use serde::Serialize;
use serde::de::DeserializeOwned;
use serde_json::Value;

pub use spec::annotations::SourceMatchClaim;
pub use spec::input_contracts::{
    ArgumentInputContract, CapturedValueContract, CommutingStatementsContract,
    ImportedPrimitiveArrayLifetimeContract, ImportedPrimitiveArrayOperandContract,
    ImportedPrimitiveArraySpreadInputContract, InitializerCallEffectInputContract,
    NativeCallIdentityInputContract, NativeOperationInputContract,
    NoAccessorInstallCallableContract, SourceUnitSelector, ValueInputContract,
};
pub use spec::vendor_marks::{VendorLevel, VendorMark};
/// Re-exported so test files can reference the spec enums behind
/// `Member::with_purity` / `Member::with_effect` without a direct `spec` dep.
pub use spec::{
    AdmissionCheck, BuiltinGlobalRoot, BunModule, CapturedValueKind, ChunkExportPurity,
    EmbeddedLoader, HostBehavior, InitializerPurity, LoaderResultForEvaluatingModule, MemberEffect,
    MemberPurity, NativeCallIdentityKind, NativeOperationKind, NodeBuiltinModule,
    NonLiteralLoaderCalls, PredefinedGlobals, ProcessPrototypeChainAccessors, ProgramPremises,
    ReentryFreeOperation, ResolvedMemberSelector, SynchronousLoadDrainsMicrotasks,
    SynchronousLoadRunsAppCallbacks, SynchronousModuleLoader,
};

use paths::path_from_module_path;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use tempfile::TempDir;

pub struct Fixture {
    pub chunk_id: String,
    pub entry_path: PathBuf,
    pub out_root: PathBuf,
    pub report_root: PathBuf,
    /// The debundler's stderr from the successful run, for asserting
    /// on warnings/notices (e.g. admission-override notices).
    pub stderr: String,
    /// The `emit_browser_harness` output root; `Some` only for
    /// [`FixtureOpts::with_browser_harness`].
    pub harness_root: Option<PathBuf>,
    pub source_path: PathBuf,
    // Held to keep the tempdir alive for the duration of assertions.
    _root: CaseWorkspace,
}

pub struct RejectedFixture {
    pub chunk_id: String,
    pub stderr: String,
    pub report_root: PathBuf,
    /// Empty spec root used by source-unit inspection queries in this flat-spec fixture.
    pub modules_root: PathBuf,
    /// Source snapshot root used to resolve graph source locations.
    pub source_root: PathBuf,
    /// The `write_js_tree` output root, exposed so dry-run callers can
    /// assert the no-output contract (only `reports/` may exist).
    pub out_root: PathBuf,
    /// The `emit_browser_harness` output root; `Some` only for
    /// [`FixtureOpts::with_browser_harness`].
    pub harness_root: Option<PathBuf>,
    // Held to keep the tempdir alive for the duration of assertions.
    _root: CaseWorkspace,
}

/// One report beside a run's chunk directory: the report root, the chunk, and
/// the file name. Every fixture kind answers for its own chunk.
fn chunk_report(report_root: &Path, chunk: &str, filename: &str) -> PathBuf {
    report_root.join(chunk).join(filename)
}

impl Fixture {
    /// The per-chunk report file `filename`, beside the run's gate evidence.
    pub fn report_path(&self, filename: &str) -> PathBuf {
        chunk_report(&self.report_root, &self.chunk_id, filename)
    }

    /// `translation_validation.json`: translation validation beside the gate's verdict.
    pub fn translation_validation(&self) -> Value {
        read_json(&self.report_path("translation_validation.json"))
    }

    pub fn effect_translation_validation(&self) -> Value {
        read_json(&self.report_path("effect_translation_validation.json"))
    }

    /// `global_resolution.json`: the report-only check that every source
    /// global of each emitted chunk is still unbound in the final output.
    pub fn global_resolution(&self) -> Value {
        read_json(&self.report_root.join("global_resolution.json"))
    }
}

/// Assert the shared unknown count across all non-lexical effect domains.
pub fn assert_unknown_effect_coverage(
    report: &Value,
    expected: u64,
    context: impl std::fmt::Display,
) {
    let unknown = &report["coverage"]["unknown_coverage"];
    let context = context.to_string();
    for domain in ["global_properties", "general_heap", "host_effects"] {
        if context.is_empty() {
            assert_eq!(
                unknown[domain], expected,
                "unknown effect domain {domain}: {report:#}"
            );
        } else {
            assert_eq!(
                unknown[domain], expected,
                "{context}; effect domain {domain}: {report:#}"
            );
        }
    }
}

/// Every source global site of every emitted chunk is still unbound in the
/// final output.
pub fn assert_global_resolution_preserved(fixture: &Fixture) {
    let report = fixture.global_resolution();
    assert_eq!(report["status"], "preserved", "{report:#}");
    for chunk in report["chunks"].as_object().expect("chunk map").values() {
        assert_eq!(chunk["findings"], serde_json::json!([]), "{report:#}");
        assert_eq!(
            chunk["required_use_count"].as_u64(),
            Some(
                chunk["preserved_use_count"].as_u64().unwrap()
                    + chunk["elided_use_count"].as_u64().unwrap()
            ),
            "{report:#}"
        );
    }
}

impl RejectedFixture {
    /// Where `--emit-on-rejection` writes the logical-module tree.
    pub fn app_root(&self) -> PathBuf {
        self.out_root.join(APP_DIR)
    }

    pub fn entry_path(&self) -> PathBuf {
        self.app_root()
            .join(path_from_module_path(&self.chunk_id))
            .join("entry.js")
    }

    pub fn gate_rejected_marker(&self) -> PathBuf {
        self.out_root.join(GATE_REJECTED_MARKER)
    }

    /// The per-chunk gate evidence report (`cycles.json` or
    /// `atomic_group_conflicts.json`).
    pub fn report_path(&self, filename: &str) -> PathBuf {
        chunk_report(&self.report_root, &self.chunk_id, filename)
    }

    /// `cycles.json`: one entry per blocking SCC, with its `modules` and `cut`.
    pub fn cycles(&self) -> Vec<Value> {
        self.read_report("cycles.json")
    }

    /// `translation_validation.json`: translation validation beside the gate's verdict.
    pub fn translation_validation(&self) -> Value {
        self.read_report("translation_validation.json")
    }

    pub fn effect_translation_validation(&self) -> Value {
        self.read_report("effect_translation_validation.json")
    }

    pub fn candidate_relocation_assessment(&self) -> Value {
        self.read_report("candidate_relocation_assessment.json")
    }

    /// `atomic_group_conflicts.json`: one entry per atomic group the spec splits, with its
    /// `claims` (source_unit, binding names, module) and `causes`.
    pub fn atomic_group_conflicts(&self) -> Vec<Value> {
        self.read_report("atomic_group_conflicts.json")
    }

    /// The `outcomes` of `selector_diagnostics.json`.
    pub fn selector_outcomes(&self) -> Vec<Value> {
        let report: Value = self.read_report("selector_diagnostics.json");
        outcomes(&report).to_vec()
    }

    fn read_report<T: DeserializeOwned>(&self, filename: &str) -> T {
        read_json_with_stderr(&self.report_path(filename), Some(&self.stderr))
    }
}

pub struct DryRunFixture {
    pub stderr: String,
    pub report_root: PathBuf,
    // Held to keep the tempdir alive for the duration of assertions.
    _root: CaseWorkspace,
}

pub fn run_fixture(opts: FixtureOpts<'_>) -> Fixture {
    run_fixture_with_args(opts, &[])
}

pub fn run_fixture_with_args(opts: FixtureOpts<'_>, extra_args: &[&str]) -> Fixture {
    run_fixture_with_options(opts, extra_args, false)
}

/// Run a fixture and export its dependency and program graphs for graph-backed
/// assertions or follow-up CLI queries.
pub fn run_fixture_with_graphs(opts: FixtureOpts<'_>) -> Fixture {
    run_fixture_with_graphs_and_args(opts, &[])
}

pub fn run_fixture_with_graphs_and_args(opts: FixtureOpts<'_>, extra_args: &[&str]) -> Fixture {
    run_fixture_with_options(opts, extra_args, true)
}

fn run_fixture_with_options(opts: FixtureOpts<'_>, extra_args: &[&str], graphs: bool) -> Fixture {
    let setup = prepare_fixture(&opts);
    run_prepared_fixture(setup, opts.chunk_id, extra_args, graphs, opts.extra_files)
}

fn run_prepared_fixture(
    setup: PreparedFixture,
    chunk_id: &str,
    extra_args: &[&str],
    graphs: bool,
    extra_files: &[(&str, &str)],
) -> Fixture {
    let mut args = Vec::new();
    if graphs {
        args.push("--graphs");
    }
    args.extend_from_slice(extra_args);
    let result = spawn_transform_with_args(&setup.spec_path, &args);
    let app_root = setup.out_root.join(APP_DIR);
    mirror_runtime_extra_files(&app_root, extra_files, result.status.success());
    assert!(
        result.status.success(),
        "debundler exited {:?}\nstdout:\n{}\nstderr:\n{}",
        result.status.code(),
        result.stdout,
        result.stderr,
    );

    let entry_path = app_root
        .join(path_from_module_path(chunk_id))
        .join("entry.js");
    runtime::audit_node_parity(
        "accepted",
        &setup.snapshot_root.join(format!("{chunk_id}.js")),
        &entry_path,
        &setup
            .report_root
            .join(chunk_id)
            .join("effect_translation_validation.json"),
    );
    Fixture {
        chunk_id: chunk_id.to_string(),
        entry_path,
        out_root: app_root,
        report_root: setup.report_root,
        stderr: result.stderr,
        harness_root: setup.browser_harness.map(|harness| harness.out_dir),
        source_path: setup.snapshot_root.join(format!("{chunk_id}.js")),
        _root: setup.root,
    }
}

/// Mirror runtime-only siblings after transformation so materialized imports can
/// resolve, and before a failed fixture's emitted tree is retained. A failed
/// pipeline may stop before producing `app/`; keep that output absent.
fn mirror_runtime_extra_files(
    app_root: &Path,
    extra_files: &[(&str, &str)],
    create_app_if_missing: bool,
) {
    if !create_app_if_missing && !app_root.is_dir() {
        return;
    }
    for (rel_path, content) in extra_files {
        write_text_file(&app_root.join(rel_path), content);
    }
}

/// What the authoritative gate decided for a fixture, and how its source and
/// the entry emitted for that spec run under Node.
pub struct GateOutcome {
    pub accepted: bool,
    pub source: CommandResult,
    pub emitted: CommandResult,
    /// The generated app tree, retained for output-contract assertions.
    pub out_root: PathBuf,
    /// The entry chunk's `candidate_relocation_assessment.json`.
    pub assessment: Value,
    // Keep the generated tree alive for callers inspecting `out_root`.
    _root: CaseWorkspace,
}

/// `debundle-run --emit-on-rejection` over a spec the gate may accept or
/// refuse: any exit other than acceptance or the gate-only rejection panics.
pub fn run_fixture_to_gate_outcome(opts: FixtureOpts<'_>) -> GateOutcome {
    let setup = prepare_fixture(&opts);
    let result = spawn_transform_with_args(&setup.spec_path, &["--emit-on-rejection"]);
    let accepted = match result.status.code() {
        Some(0) => true,
        Some(3) => false,
        code => {
            panic!(
                "debundler exited {code:?}\nstdout:\n{}\nstderr:\n{}",
                result.stdout, result.stderr
            )
        }
    };
    let app_root = setup.out_root.join(APP_DIR);
    mirror_runtime_extra_files(&app_root, opts.extra_files, true);
    GateOutcome {
        accepted,
        source: runtime::run_node_script(
            &setup.snapshot_root.join(format!("{}.js", opts.chunk_id)),
        ),
        emitted: runtime::run_node_script(
            &app_root
                .join(path_from_module_path(opts.chunk_id))
                .join("entry.js"),
        ),
        out_root: app_root.clone(),
        assessment: read_json(
            &setup
                .report_root
                .join(opts.chunk_id)
                .join("candidate_relocation_assessment.json"),
        ),
        _root: setup.root,
    }
}

/// Runs `opts` and asserts the realizability gate rejected it: returns the blocking SCC of
/// `cycles.json` whose modules include every one of `modules`.
pub fn expect_cycle_rejection(opts: FixtureOpts<'_>, modules: &[&str]) -> Value {
    run_rejection_fixture(opts).assert_cycle(modules, false)
}

/// [`expect_cycle_rejection`] for a cycle whose cut has a side-effect ordering (`sequenced`) edge.
pub fn expect_sequenced_cycle_rejection(opts: FixtureOpts<'_>, modules: &[&str]) {
    run_rejection_fixture(opts).assert_cycle(modules, true);
}

/// Runs `opts` and asserts the atomic-group check rejected it: some conflict of
/// `atomic_group_conflicts.json` has claims in every one of `modules` and every one of `causes`.
pub fn expect_atomic_conflict_rejection(opts: FixtureOpts<'_>, modules: &[&str], causes: &[&str]) {
    run_rejection_fixture(opts).assert_atomic_conflict(modules, causes);
}

impl RejectedFixture {
    /// Find the blocking SCC containing all requested modules, optionally requiring a sequenced cut.
    pub fn assert_cycle(&self, modules: &[&str], sequenced: bool) -> Value {
        let cycles = self.cycles();
        let scc = cycles
            .iter()
            .find(|scc| {
                let members = scc["modules"].as_array().expect("SCC modules");
                modules.iter().all(|module| {
                    members
                        .iter()
                        .any(|member| member.as_str() == Some(*module))
                })
            })
            .cloned()
            .unwrap_or_else(|| panic!("no blocking SCC contains {modules:?}: {cycles:#?}"));
        if sequenced {
            assert!(
                scc["cut"]
                    .as_array()
                    .expect("SCC cut")
                    .iter()
                    .any(|edge| edge["kind"] == "sequenced"),
                "no sequenced edge in the cut: {scc:#}"
            );
        }
        scc
    }

    pub fn assert_stderr_contains_all(&self, tokens: &[&str]) {
        let missing: Vec<_> = tokens
            .iter()
            .copied()
            .filter(|token| !self.stderr.contains(token))
            .collect();
        assert!(
            missing.is_empty(),
            "stderr missing {missing:?}\nstderr:\n{}",
            self.stderr
        );
    }

    pub fn assert_atomic_conflict(&self, modules: &[&str], causes: &[&str]) {
        let conflicts = self.atomic_group_conflicts();
        assert!(
            conflicts.iter().any(|conflict| {
                let claims = conflict["claims"].as_array().expect("conflict claims");
                let conflict_causes = conflict["causes"].as_array().expect("conflict causes");
                modules.iter().all(|module| {
                    claims
                        .iter()
                        .any(|claim| claim["module"].as_str() == Some(*module))
                }) && causes.iter().all(|cause| {
                    conflict_causes
                        .iter()
                        .any(|candidate| candidate.as_str() == Some(*cause))
                })
            }),
            "no atomic-group conflict claimed by {modules:?} with causes {causes:?}: {conflicts:#?}"
        );
    }
}

/// Runs `opts` and asserts the selector pass rejected it: returns the outcome of `kind` placed
/// in `logical_module`.
pub fn expect_selector_outcome(opts: FixtureOpts<'_>, kind: &str, logical_module: &str) -> Value {
    let outcomes = run_rejection_fixture(opts).selector_outcomes();
    find_outcome_in_module(&outcomes, kind, logical_module).clone()
}

/// Runs `opts` and asserts it is rejected with stderr naming every one of `tokens`: identifiers,
/// paths or code tokens, matched case-sensitively. For a rejection with no report under the
/// report root, or a rendering whose identifiers are under test; otherwise assert on the report.
pub fn expect_rejection_containing_all(opts: FixtureOpts<'_>, tokens: &[&str]) {
    run_rejection_fixture(opts).assert_stderr_contains_all(tokens);
}

pub fn run_rejection_fixture(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_args(opts, &[], 1)
}

/// Like [`run_rejection_fixture`] but with `debundle-run --emit-on-rejection`,
/// for a spec whose only failure is the gate's rejection: the run exits with
/// the gate-rejected status, and the logical-module tree is written under
/// [`RejectedFixture::app_root`] marked unrunnable.
pub fn run_emit_on_rejection_fixture(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_args(opts, &["--emit-on-rejection"], 3)
}

pub fn run_emit_on_rejection_fixture_with_graphs(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_graphs_and_args(opts, &["--emit-on-rejection"], 3)
}

/// The xfail form of a positive the gate still refuses: the split is valid
/// (the tree emitted on rejection prints `expected_stdout`, the source's
/// output) but not provable yet, and today's refusal is the typed candidate
/// status `pending`, returned with the assessment for the caller's own typed
/// reason. Once the gate accepts the split this fails so the caller
/// is converted to a positive.
pub fn assert_pending_split_preserves_output(
    opts: FixtureOpts<'_>,
    pending: &str,
    expected_stdout: &str,
) -> Value {
    let rejected = run_rejection_fixture_with_options(
        opts,
        &["--emit-on-rejection"],
        3,
        false,
        "capability landed: convert this pending split to a positive",
    );
    assert_node_output(&rejected.entry_path(), expected_stdout, "");
    let assessment = rejected.candidate_relocation_assessment();
    assert_eq!(assessment["legacy_gate_accepts"], false, "{assessment:#}");
    assert_eq!(assessment["status"], pending, "{assessment:#}");
    assessment
}

/// `debundle-run --emit-on-rejection` over a spec that fails for more than
/// the gate's rejection: the run exits 1 like any other refusal.
pub fn run_emit_on_rejection_failure_fixture(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_args(opts, &["--emit-on-rejection"], 1)
}

/// Asserts `entry_path` is a parseable module that opens with the
/// gate-rejected banner: a leading `//` comment block naming the
/// `GATE_REJECTED` marker and `evidence_report`.
pub fn assert_gate_rejected_banner(entry_path: &Path, evidence_report: &Path) {
    let code = fs::read_to_string(entry_path)
        .unwrap_or_else(|e| panic!("read {}: {e}", entry_path.display()));
    parse_module(&code);
    let banner: Vec<&str> = code
        .lines()
        .take_while(|line| line.starts_with("//"))
        .collect();
    assert!(
        banner
            .first()
            .is_some_and(|line| line.contains(GATE_REJECTED_MARKER)),
        "entry must open with the {GATE_REJECTED_MARKER} banner:\n{code}"
    );
    let evidence = evidence_report.to_str().unwrap();
    assert!(
        banner.iter().any(|line| line.contains(evidence)),
        "banner must name {evidence}:\n{code}"
    );
}

/// Like [`run_rejection_fixture`] but with `debundle-run --dry-run`.
pub fn run_dry_run_rejection_fixture(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_args(opts, &["--dry-run"], 1)
}

pub fn run_dry_run_rejection_fixture_with_graphs(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_graphs_and_args(opts, &["--dry-run"], 1)
}

/// Like [`run_dry_run_rejection_fixture`] but opts out of the default
/// keep-going diagnostics and stops at the first supported failure.
fn run_fail_fast_dry_run_rejection_fixture(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_args(opts, &["--dry-run", "--fail-fast"], 1)
}

/// Runs `fixture` keep-going and with `--fail-fast`, both dry. Keep-going
/// reports every outcome, at least two; fail-fast fails with exactly one of
/// those lines, of `kind`, and no other. Returns that line.
pub fn assert_fail_fast_stops_at_first_outcome<'a>(
    fixture: impl Fn() -> FixtureOpts<'a>,
    kind: &str,
) -> String {
    let keep_going = run_dry_run_rejection_fixture(fixture());
    assert_stderr_lists_every_outcome(
        &keep_going.stderr,
        &read_selector_outcomes(&keep_going.report_root),
    );
    let reported = reported_outcome_lines(&keep_going.stderr);
    assert!(
        reported.len() >= 2,
        "the fixture needs outcomes after the first: {reported:#?}"
    );

    let fail_fast = run_fail_fast_dry_run_rejection_fixture(fixture());
    let stopped_at = reported
        .iter()
        .filter(|line| fail_fast.stderr.contains(line.as_str()))
        .collect::<Vec<_>>();
    let [line] = stopped_at[..] else {
        panic!(
            "fail-fast must report exactly one outcome, got {stopped_at:#?}\nstderr:\n{}",
            fail_fast.stderr
        );
    };
    assert!(
        line.starts_with(&format!("[{kind}] ")),
        "fail-fast stopped at {line:?}, expected a {kind} outcome"
    );
    line.clone()
}

/// Run `debundle-run --dry-run` over `opts` and assert it succeeds. The report
/// root holds whatever the pass still writes on success, such as selector
/// warnings in `selector_diagnostics.json`.
pub fn run_dry_run_fixture(opts: FixtureOpts<'_>) -> DryRunFixture {
    let setup = prepare_fixture(&opts);
    let result = spawn_transform_with_args(&setup.spec_path, &["--dry-run"]);
    assert!(
        result.status.success(),
        "debundler exited {:?}\nstdout:\n{}\nstderr:\n{}",
        result.status.code(),
        result.stdout,
        result.stderr,
    );
    DryRunFixture {
        stderr: result.stderr,
        report_root: setup.report_root,
        _root: setup.root,
    }
}

/// `exit_code` is 1 for a refused spec, or the gate-rejected status of an
/// `--emit-on-rejection` run; a panic exits 101 and is no refusal.
pub fn run_rejection_fixture_with_args(
    opts: FixtureOpts<'_>,
    extra_args: &[&str],
    exit_code: i32,
) -> RejectedFixture {
    run_rejection_fixture_with_options(
        opts,
        extra_args,
        exit_code,
        false,
        "expected spec to be rejected",
    )
}

/// Run a rejected fixture and export its dependency and program graphs for
/// graph-backed assertions or follow-up CLI queries.
pub fn run_rejection_fixture_with_graphs(opts: FixtureOpts<'_>) -> RejectedFixture {
    run_rejection_fixture_with_graphs_and_args(opts, &[], 1)
}

pub fn run_rejection_fixture_with_graphs_and_args(
    opts: FixtureOpts<'_>,
    extra_args: &[&str],
    exit_code: i32,
) -> RejectedFixture {
    run_rejection_fixture_with_options(
        opts,
        extra_args,
        exit_code,
        true,
        "expected spec to be rejected",
    )
}

fn run_rejection_fixture_with_options(
    opts: FixtureOpts<'_>,
    extra_args: &[&str],
    exit_code: i32,
    graphs: bool,
    unexpected_status: &str,
) -> RejectedFixture {
    let setup = prepare_fixture(&opts);
    run_prepared_rejection_fixture(
        setup,
        opts.chunk_id,
        extra_args,
        exit_code,
        graphs,
        unexpected_status,
        opts.extra_files,
    )
}

fn run_prepared_rejection_fixture(
    setup: PreparedFixture,
    chunk_id: &str,
    extra_args: &[&str],
    exit_code: i32,
    graphs: bool,
    unexpected_status: &str,
    extra_files: &[(&str, &str)],
) -> RejectedFixture {
    let mut args = Vec::new();
    if graphs {
        args.push("--graphs");
    }
    args.extend_from_slice(extra_args);
    let result = spawn_transform_with_args(&setup.spec_path, &args);
    mirror_runtime_extra_files(
        &setup.out_root.join(APP_DIR),
        extra_files,
        result.status.success(),
    );
    assert_eq!(
        result.status.code(),
        Some(exit_code),
        "{unexpected_status}\nstdout:\n{}\nstderr:\n{}",
        result.stdout,
        result.stderr,
    );
    runtime::audit_rejected_node_parity(&setup, &args, chunk_id);
    RejectedFixture {
        chunk_id: chunk_id.to_string(),
        stderr: result.stderr,
        report_root: setup.report_root,
        modules_root: setup.modules_root,
        source_root: setup.snapshot_root,
        out_root: setup.out_root,
        harness_root: setup.browser_harness.map(|harness| harness.out_dir),
        _root: setup.root,
    }
}

/// A written transform spec ready to feed to a `debundle` subcommand other
/// than `run` (e.g. `spec validate`). The held [`CaseWorkspace`] keeps the spec,
/// source snapshot, and js-list alive for the duration of the test.
pub struct ValidateFixture {
    pub spec_path: PathBuf,
    _root: CaseWorkspace,
}

/// Materialize `opts` into an on-disk transform spec without running the
/// pipeline. Lets a CLI test point `debundle spec validate --spec <path>` at
/// exactly the same fixture shape the keep-going materialize tests build.
impl ValidateFixture {
    pub fn workspace(&self) -> CaseWorkspace {
        self._root.clone()
    }
}

pub fn write_validate_fixture_spec(opts: FixtureOpts<'_>) -> ValidateFixture {
    let setup = prepare_fixture(&opts);
    ValidateFixture {
        spec_path: setup.spec_path,
        _root: setup.root,
    }
}

/// `debundle spec validate --spec --report-only --format json` over `opts`, parsed;
/// panics on a non-zero exit.
pub fn validate_json(opts: FixtureOpts<'_>) -> Value {
    let fixture = write_validate_fixture_spec(opts);
    let out = run_spec_validate(&fixture.spec_path, &["--format", "json"]);
    assert!(
        out.status.success(),
        "spec validate exited non-zero: stderr={}",
        out.stderr
    );
    serde_json::from_str(&out.stdout)
        .unwrap_or_else(|err| panic!("parse validate json: {err}\nstdout:\n{}", out.stdout))
}

/// The `outcomes` array of a selector-outcome report.
pub fn outcomes(report: &Value) -> &[Value] {
    report["outcomes"]
        .as_array()
        .unwrap_or_else(|| panic!("outcomes must be an array: {report:#}"))
}

/// Run `debundle spec validate --spec <path> --report-only <extra_args>` and
/// return its captured stdio + exit status.
pub fn run_spec_validate(spec_path: &Path, extra_args: &[&str]) -> CommandResult {
    let bin = debundler_path();
    CommandResult::from(
        case_commands::debundle_fixture_output(
            Command::new(&bin)
                .args(["spec", "validate", "--spec"])
                .arg(spec_path)
                .arg("--report-only")
                .args(extra_args),
            spec_path,
        )
        .unwrap_or_else(|e| panic!("{e}")),
    )
}

/// Run `debundle spec lint --spec <path> --format json <extra_args>` and parse
/// its report; panics on a non-zero exit.
pub fn spec_lint_json(spec_path: &Path, extra_args: &[&str]) -> Value {
    let bin = debundler_path();
    let out = CommandResult::from(
        case_commands::debundle_fixture_output(
            Command::new(&bin)
                .args(["spec", "lint", "--spec"])
                .arg(spec_path)
                .args(["--format", "json"])
                .args(extra_args),
            spec_path,
        )
        .unwrap_or_else(|e| panic!("{e}")),
    );
    assert!(
        out.status.success(),
        "spec lint exited non-zero: {}",
        out.stderr
    );
    serde_json::from_str(&out.stdout)
        .unwrap_or_else(|err| panic!("parse spec lint json: {err}\nstdout:\n{}", out.stdout))
}

pub fn assert_same_module_bytes(left: &Fixture, right: &Fixture, module_path: &str) {
    let read = |fixture: &Fixture| {
        fs::read(fixture.out_root.join(module_path))
            .unwrap_or_else(|error| panic!("read {module_path}: {error}"))
    };
    assert_eq!(
        read(left),
        read(right),
        "provider bytes changed at {module_path}"
    );
}

pub fn assert_module_source(
    out_root: &Path,
    module_path: &str,
    contains: &[&str],
    does_not_contain: &[&str],
) {
    assert_source_file(&out_root.join(module_path), contains, does_not_contain);
}

pub fn assert_source_file(path: &Path, contains: &[&str], does_not_contain: &[&str]) {
    let code = fs::read_to_string(path).unwrap_or_else(|e| panic!("read {}: {e}", path.display()));
    for needle in contains {
        assert!(
            code.contains(*needle),
            "{} did not contain {needle:?}\n--- {} ---\n{code}",
            path.display(),
            path.display(),
        );
    }
    for needle in does_not_contain {
        assert!(
            !code.contains(*needle),
            "{} unexpectedly contained {needle:?}\n--- {} ---\n{code}",
            path.display(),
            path.display(),
        );
    }
}

/// Asserts that the one line of `module_path` starting with `below_prefix`
/// is immediately preceded by the line `above` (e.g. a `// comment` line).
pub fn assert_line_directly_above(
    out_root: &Path,
    module_path: &str,
    above: &str,
    below_prefix: &str,
) {
    let code = fs::read_to_string(out_root.join(module_path))
        .unwrap_or_else(|e| panic!("read {module_path}: {e}"));
    let lines: Vec<&str> = code.lines().collect();
    let below_indices: Vec<usize> = lines
        .iter()
        .enumerate()
        .filter(|(_, line)| line.starts_with(below_prefix))
        .map(|(index, _)| index)
        .collect();
    let [below_index] = below_indices[..] else {
        panic!(
            "expected exactly one line starting with {below_prefix:?} in {module_path}, found {}\n--- {module_path} ---\n{code}",
            below_indices.len(),
        );
    };
    assert!(
        below_index > 0 && lines[below_index - 1] == above,
        "expected {above:?} directly above {below_prefix:?} in {module_path}\n--- {module_path} ---\n{code}",
    );
}

pub fn assert_pure_cycle_break_with_opts(
    opts: FixtureOpts<'_>,
    module_path: &str,
    contains: &[&str],
    does_not_contain: &[&str],
    expected_stdout: &str,
) -> Fixture {
    let fixture = run_fixture(opts);
    assert_module_source(
        &fixture.out_root,
        &format!("{}/modules/{module_path}.js", fixture.chunk_id),
        contains,
        does_not_contain,
    );
    assert_entry_output(&fixture, expected_stdout);
    fixture
}

pub fn assert_pure_cycle_break_with_graphs_and_opts(
    opts: FixtureOpts<'_>,
    module_path: &str,
    contains: &[&str],
    does_not_contain: &[&str],
    expected_stdout: &str,
) -> Fixture {
    let fixture = run_fixture_with_graphs(opts);
    assert_module_source(
        &fixture.out_root,
        &format!("{}/modules/{module_path}.js", fixture.chunk_id),
        contains,
        does_not_contain,
    );
    assert_entry_output(&fixture, expected_stdout);
    fixture
}

pub fn expect_pure_cycle_rejection(opts: FixtureOpts<'_>, module_path: &str) {
    expect_cycle_rejection(opts, &[module_path, "residual"]);
}

pub fn assert_file_ends_with_single_newline(out_root: &Path, module_path: &str) {
    let code = fs::read_to_string(out_root.join(module_path))
        .unwrap_or_else(|e| panic!("read {module_path}: {e}"));
    let terminal_newlines = code
        .as_bytes()
        .iter()
        .rev()
        .take_while(|&&byte| byte == b'\n')
        .count();
    assert_eq!(
        terminal_newlines, 1,
        "{module_path} must end with exactly one newline:\n{code:?}",
    );
}

/// Real source files plus a serialized spec, ready for any CLI execution mode.
struct PreparedFixture {
    root: CaseWorkspace,
    spec_path: PathBuf,
    out_root: PathBuf,
    report_root: PathBuf,
    snapshot_root: PathBuf,
    modules_root: PathBuf,
    js_list_path: PathBuf,
    browser_harness: Option<BrowserHarnessFixture>,
}

/// `emit_browser_harness` inputs of a fixture: a snapshot `index.html`
/// loading the entry chunk as a module script, and its asset summary.
pub(crate) struct BrowserHarnessFixture {
    pub(crate) asset_summary_path: PathBuf,
    pub(crate) out_dir: PathBuf,
}

fn prepare_fixture(opts: &FixtureOpts<'_>) -> PreparedFixture {
    let root = CaseWorkspace::default();
    let extracted_root = root.path().join("extracted");
    let out_root = root.path().join("out");
    let report_root = out_root.join("reports").join("tree");
    let snapshot_root = root.path().join("snapshot");
    let modules_root = root.path().join("modules/main");
    fs::create_dir_all(&extracted_root).unwrap();
    fs::create_dir_all(&out_root).unwrap();
    fs::create_dir_all(&snapshot_root).unwrap();
    fs::create_dir_all(&modules_root).unwrap();

    let browser_harness = opts.browser_harness.then(|| {
        write_text_file(
            &snapshot_root.join("index.html"),
            &format!(
                "<!doctype html>\n<script type=\"module\" src=\"./{}.js\"></script>\n",
                opts.chunk_id
            ),
        );
        let asset_summary_path = extracted_root.join("asset-summary.json");
        write_text_file(
            &asset_summary_path,
            r#"{"entryPoints":{"html":"index.html"}}"#,
        );
        BrowserHarnessFixture {
            asset_summary_path,
            out_dir: root.path().join("harness"),
        }
    });

    // Mark the snapshot tree as ESM so node loads emitted .js files as modules.
    write_text_file(
        &snapshot_root.join("package.json"),
        "{\n  \"type\": \"module\"\n}\n",
    );

    let entry_file = format!("{}.js", opts.chunk_id);
    write_text_file(&snapshot_root.join(&entry_file), opts.source);
    for (rel_path, content) in opts.extra_files {
        write_text_file(&snapshot_root.join(rel_path), content);
    }

    // `extra_chunks` are listed in js-files.txt so they are parsed and
    // analyzed (their exports feed the cross-module oracle), unlike
    // `extra_files` which are runtime-only siblings.
    let list_entry =
        |chunk_id: &str, file: &str| match opts.source_paths.iter().find(|(id, _)| *id == chunk_id)
        {
            Some((_, source_path)) => format!("{file}\t{source_path}\n"),
            None => format!("{file}\n"),
        };
    let mut js_list = list_entry(opts.chunk_id, &entry_file);
    for (chunk_id, source) in opts.extra_chunks {
        let chunk_file = format!("{chunk_id}.js");
        write_text_file(&snapshot_root.join(&chunk_file), source);
        js_list.push_str(&list_entry(chunk_id, &chunk_file));
    }
    let js_list_path = extracted_root.join("js-files.txt");
    write_text_file(&js_list_path, &js_list);

    let setup = PreparedFixture {
        spec_path: root.path().join("transform_spec.yaml"),
        root,
        out_root,
        report_root,
        snapshot_root,
        modules_root,
        js_list_path,
        browser_harness,
    };
    let mut spec = serde_json::to_value(build_spec(opts, &setup)).expect("serialize spec");
    for (key, value) in &opts.raw_spec_keys {
        spec[*key] = value.clone();
    }
    write_yaml_file(&setup.spec_path, &spec);
    setup
}

/// Slugified test path for the current `#[test]` thread, used as the
/// tempdir prefix so failed runs are easy to pick out of `/tmp` without
/// each test having to repeat its own name.
fn current_test_prefix() -> String {
    let thread = std::thread::current();
    let slug: String = thread
        .name()
        .unwrap_or("unknown")
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() {
                c.to_ascii_lowercase()
            } else {
                '-'
            }
        })
        .collect();
    let compact = slug
        .split('-')
        .filter(|part| !part.is_empty())
        .collect::<Vec<_>>()
        .join("-");
    format!("debundle-e2e-{compact}-")
}

/// Failed fixture artifact directories retained by the current test thread.
pub fn failed_fixture_dirs_for_current_test() -> Vec<PathBuf> {
    let outputs = PathBuf::from(
        std::env::var_os("TEST_UNDECLARED_OUTPUTS_DIR")
            .expect("Bazel undeclared outputs directory is set"),
    )
    .join("failed-fixtures");
    let prefix = current_test_prefix();
    let Ok(entries) = fs::read_dir(outputs) else {
        return Vec::new();
    };
    let mut directories = entries
        .map(|entry| entry.expect("read failed fixture output entry"))
        .filter(|entry| {
            entry.file_type().is_ok_and(|file_type| file_type.is_dir())
                && entry.file_name().to_string_lossy().starts_with(&prefix)
        })
        .map(|entry| entry.path())
        .collect::<Vec<_>>();
    directories.sort();
    directories
}

pub fn write_text_file(path: &Path, content: &str) {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent).unwrap();
    }
    fs::write(path, content).unwrap();
}

/// Parse a CLI invocation's stdout as JSON, panicking with both stdio streams
/// on failure so a non-JSON (e.g. error) stdout is legible in the test log.
pub fn parse_stdout_json(out: &std::process::Output) -> Value {
    serde_json::from_slice(&out.stdout).unwrap_or_else(|err| {
        panic!(
            "stdout is not JSON ({err})\nstdout:\n{}\nstderr:\n{}",
            String::from_utf8_lossy(&out.stdout),
            String::from_utf8_lossy(&out.stderr),
        )
    })
}

/// Run `debundle <args>` and return its raw output.
pub fn run_debundle(args: &[&str]) -> std::process::Output {
    debundle_tool_output(&debundler_path(), args)
}

/// Run `debundle-run <args>` and return its raw output.
pub fn run_materializer(args: &[&str]) -> std::process::Output {
    debundle_tool_output(&runner_path(), args)
}

fn debundle_tool_output(binary: &Path, args: &[&str]) -> std::process::Output {
    let mut command = Command::new(binary);
    command.args(args);
    let hint = case_commands::command_hint(&command);
    if !hint.as_os_str().is_empty() {
        command.current_dir(&hint);
    }
    case_commands::debundle_fixture_output(&mut command, &hint)
        .unwrap_or_else(|err| panic!("{err}"))
}

/// Run `debundle spec synthesize-selectors --modules <dir> [extra...]`, asserting
/// success and returning the raw output for the caller to parse.
pub fn run_synthesize_selectors(modules: &Path, extra: &[&str]) -> std::process::Output {
    let mut args = vec![
        "spec",
        "synthesize-selectors",
        "--modules",
        modules.to_str().unwrap(),
    ];
    args.extend_from_slice(extra);
    let out = run_debundle(&args);
    assert!(
        out.status.success(),
        "non-zero exit\nstdout:\n{}\nstderr:\n{}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    out
}

pub fn write_yaml_file<T: Serialize + ?Sized>(path: &Path, value: &T) {
    // `serde_json` is built with `arbitrary_precision` workspace-wide (feature
    // unification), which makes `serde_yaml` emit a `serde_json::Value::Number`
    // as a map — so a spec carrying a number (e.g. `no_reentry_call.callback_arguments`)
    // round-trips as garbage. Serialize to JSON first (serde_json serializes its
    // own arbitrary-precision numbers correctly), then re-emit as YAML. JSON is a
    // YAML subset, so the debundler's serde_yaml reader parses it unchanged.
    let json = serde_json::to_string(value).expect("serialize spec to JSON");
    let yaml: serde_yaml::Value = serde_yaml::from_str(&json).expect("reparse JSON as YAML");
    fs::write(path, format!("{}\n", serde_yaml::to_string(&yaml).unwrap())).unwrap();
}

pub fn read_jsonl(path: &Path) -> Vec<Value> {
    let input = std::io::BufReader::new(
        fs::File::open(path).unwrap_or_else(|error| panic!("reading {}: {error}", path.display())),
    );
    std::io::BufRead::lines(input)
        .map(|line| serde_json::from_str(&line.expect("JSONL line")).expect("valid JSONL row"))
        .collect()
}

pub fn read_json<T: DeserializeOwned>(path: &Path) -> T {
    read_json_with_stderr(path, None)
}

pub fn read_gzip_json<T: DeserializeOwned>(path: &Path) -> T {
    report_io::read_json_gzip(path)
        .unwrap_or_else(|err| panic!("parse gzip JSON report {}: {err}", path.display()))
}

fn read_json_with_stderr<T: DeserializeOwned>(path: &Path, stderr: Option<&str>) -> T {
    let context = stderr
        .map(|stderr| format!("\ndebundler stderr:\n{stderr}"))
        .unwrap_or_default();
    report_io::read_json(path)
        .unwrap_or_else(|err| panic!("parse JSON report {}: {err}{context}", path.display()))
}

pub fn debundler_path() -> PathBuf {
    tool_path("DEBUNDLE_TEST_DEBUNDLER")
}

pub fn runner_path() -> PathBuf {
    tool_path("DEBUNDLE_TEST_RUNNER")
}

pub fn analyzer_path() -> PathBuf {
    tool_path("DEBUNDLE_TEST_ANALYZER")
}

pub fn resolver_path() -> PathBuf {
    tool_path("DEBUNDLE_TEST_RESOLVER")
}

pub fn projector_path() -> PathBuf {
    tool_path("DEBUNDLE_TEST_PROJECTOR")
}

fn tool_path(variable: &str) -> PathBuf {
    let relative = std::env::var(variable).unwrap_or_else(|_| panic!("{variable} runfile label"));
    let r = Runfiles::create().expect("create runfiles");
    rlocation!(r, relative.as_str())
        .unwrap_or_else(|| panic!("could not resolve tool runfile: {relative}"))
}

/// A release binary installed in an empty directory, invoked without Bazel runfiles.
pub struct StandaloneDebundle {
    _dir: TempDir,
    bin: PathBuf,
}

impl StandaloneDebundle {
    pub fn install_cli() -> Self {
        let dir = TempDir::with_prefix(current_test_prefix()).expect("create install dir");
        let cli = dir.path().join("debundle");
        fs::copy(debundler_path(), &cli).expect("install debundle");
        fs::copy(runner_path(), dir.path().join("debundle-run"))
            .expect("install paired debundle-run");
        Self {
            _dir: dir,
            bin: cli,
        }
    }

    pub fn install_runner() -> Self {
        let dir = TempDir::with_prefix(current_test_prefix()).expect("create install dir");
        let runner = dir.path().join("debundle-run");
        fs::copy(runner_path(), &runner).expect("install debundle-run");
        Self {
            _dir: dir,
            bin: runner,
        }
    }

    pub fn run(&self, args: &[&str]) -> CommandResult {
        let mut command = Command::new(&self.bin);
        command.args(args).env_clear();
        let hint = case_commands::command_hint(&command);
        if !hint.as_os_str().is_empty() {
            command.current_dir(&hint);
        }
        let output = case_commands::isolated_debundle_output(&mut command, &hint)
            .unwrap_or_else(|e| panic!("{e}"));
        CommandResult::from(output)
    }
}

pub struct CommandResult {
    pub stdout: String,
    pub stderr: String,
    pub status: std::process::ExitStatus,
}

impl From<std::process::Output> for CommandResult {
    fn from(output: std::process::Output) -> Self {
        Self {
            stdout: String::from_utf8_lossy(&output.stdout).into_owned(),
            stderr: String::from_utf8_lossy(&output.stderr).into_owned(),
            status: output.status,
        }
    }
}

/// `debundle spec validate --modules <modules_root> --source-file <source_file>
/// --report-only`: the source-only diagnostic preflight.
pub fn run_source_only_validate(
    modules_root: &Path,
    source_file: &Path,
    extra_args: &[&str],
) -> CommandResult {
    CommandResult::from(source_only_validate_output(
        modules_root,
        source_file,
        extra_args,
    ))
}

/// Run the source-only preflight and parse its JSON report after a successful exit.
pub fn run_source_only_validate_json(modules_root: &Path, source_file: &Path) -> Value {
    let output = source_only_validate_output(modules_root, source_file, &["--format", "json"]);
    process::assert_success(&output);
    parse_stdout_json(&output)
}

fn source_only_validate_output(
    modules_root: &Path,
    source_file: &Path,
    extra_args: &[&str],
) -> std::process::Output {
    debundle_fixture_output(
        Command::new(debundler_path())
            .args(["spec", "validate", "--modules"])
            .arg(modules_root)
            .arg("--source-file")
            .arg(source_file)
            .arg("--report-only")
            .args(extra_args),
        source_file,
    )
    .unwrap_or_else(|e| panic!("{e}"))
}

/// `debundle spec match-selector --source-file <source_file> --match <selector>
/// --format json`, parsed; panics on a non-zero exit.
pub fn run_match_selector(source_file: &Path, selector: &str, extra_args: &[&str]) -> Value {
    let bin = debundler_path();
    let result = CommandResult::from(
        debundle_fixture_output(
            Command::new(&bin)
                .args(["spec", "match-selector", "--source-file"])
                .arg(source_file)
                .args(["--match", selector, "--format", "json"])
                .args(extra_args),
            source_file,
        )
        .unwrap_or_else(|e| panic!("{e}")),
    );
    assert!(
        result.status.success(),
        "match-selector exited {:?}\nstdout:\n{}\nstderr:\n{}",
        result.status.code(),
        result.stdout,
        result.stderr,
    );
    serde_json::from_str(&result.stdout).unwrap_or_else(|e| {
        panic!(
            "match-selector stdout is not JSON ({e}):\n{}",
            result.stdout
        )
    })
}

/// The `outcomes` of the `static/app` chunk's `selector_diagnostics.json`
/// under a `debundle-run --dry-run` report root.
pub fn read_selector_outcomes(report_root: &Path) -> Vec<Value> {
    read_chunk_selector_outcomes(report_root, "static/app")
}

/// The `outcomes` of `chunk`'s `selector_diagnostics.json` under a report root.
pub fn read_chunk_selector_outcomes(report_root: &Path, chunk: &str) -> Vec<Value> {
    let report: Value = read_json(&report_root.join(chunk).join("selector_diagnostics.json"));
    report["outcomes"]
        .as_array()
        .unwrap_or_else(|| panic!("outcomes must be an array: {report:#}"))
        .clone()
}

/// The outcome lines of a `debundle-run` stderr report, each from its `[kind]` tag on.
pub fn reported_outcome_lines(stderr: &str) -> Vec<String> {
    stderr
        .lines()
        .filter_map(|line| line.strip_prefix("  - ["))
        .map(|line| format!("[{line}"))
        .collect()
}

/// Asserts the stderr report has no outcome line beyond `outcomes`' records, and for each
/// record exactly one line that opens with its kind, chunk and logical module and names its
/// entity before the description. Names the description mentions (a conflict's other
/// selectors) do not count.
pub fn assert_stderr_lists_every_outcome(stderr: &str, outcomes: &[Value]) {
    let lines = reported_outcome_lines(stderr);
    assert_eq!(
        lines.len(),
        outcomes.len(),
        "the report must have one line per recorded outcome\nstderr:\n{stderr}\nrecorded: {outcomes:#?}"
    );
    for record in outcomes {
        let opening = format!(
            "[{}] {}::{} ",
            record["outcome"]["kind"].as_str().unwrap(),
            record["chunk"].as_str().unwrap(),
            record["placement"]["logical_module"].as_str().unwrap(),
        );
        let entity = &record["placement"]["entity"];
        let entity = match entity["export"].as_str() {
            Some(name) => format!("`{name}`"),
            None => format!("anonymous_statements[{}]", entity["anonymous_statement"]),
        };
        let matching = lines
            .iter()
            .filter(|line| {
                let (head, _description) = line.split_once(": ").unwrap_or((line, ""));
                head.starts_with(&opening) && head.contains(&entity)
            })
            .count();
        assert_eq!(
            matching, 1,
            "the report must have exactly one line for {record:#}\nstderr:\n{stderr}"
        );
    }
}

/// The outcome record of `kind` placed in `logical_module`.
pub fn find_outcome_in_module<'a>(
    outcomes: &'a [Value],
    kind: &str,
    logical_module: &str,
) -> &'a Value {
    outcomes
        .iter()
        .find(|record| {
            record["outcome"]["kind"] == kind
                && record["placement"]["logical_module"] == logical_module
        })
        .unwrap_or_else(|| panic!("missing {kind} outcome in {logical_module}: {outcomes:#?}"))
}

/// The outcome record of `kind` whose entity is the export `export_name`.
pub fn find_outcome<'a>(outcomes: &'a [Value], kind: &str, export_name: &str) -> &'a Value {
    outcomes
        .iter()
        .find(|record| {
            record["outcome"]["kind"] == kind
                && record["placement"]["entity"]["export"] == export_name
        })
        .unwrap_or_else(|| panic!("missing {kind} outcome for export {export_name}: {outcomes:#?}"))
}

fn spawn_transform_with_args(spec_path: &Path, extra_args: &[&str]) -> CommandResult {
    let bin = runner_path();
    CommandResult::from(
        case_commands::debundle_fixture_output(
            Command::new(&bin)
                .current_dir(spec_path.parent().expect("fixture spec parent"))
                .arg("--spec")
                .arg(spec_path)
                .args(extra_args),
            spec_path,
        )
        .unwrap_or_else(|e| panic!("spawn debundler {}: {e}", bin.display())),
    )
}

/// Run `debundle-run --spec <path> [--package-root <name>=<dir> ...]` and return its
/// captured stdio + exit status. Used by tests that exercise pipeline stages
/// outside the logical-modules harness in [`run_fixture`].
pub fn run_debundler(spec_path: &Path, package_roots: &[(&str, &Path)]) -> CommandResult {
    run_debundler_with_args(spec_path, package_roots, &[])
}

pub fn run_debundler_with_args(
    spec_path: &Path,
    package_roots: &[(&str, &Path)],
    extra_args: &[&str],
) -> CommandResult {
    let bin = runner_path();
    let mut command = Command::new(&bin);
    command.arg("--spec").arg(spec_path);
    command.args(extra_args);
    for (name, dir) in package_roots {
        command
            .arg("--package-root")
            .arg(format!("{name}={}", dir.display()));
    }
    let hint = case_commands::command_hint(&command);
    if !hint.as_os_str().is_empty() {
        command.current_dir(&hint);
    }
    CommandResult::from(
        case_commands::debundle_fixture_output(&mut command, spec_path)
            .unwrap_or_else(|e| panic!("spawn debundler {}: {e}", bin.display())),
    )
}

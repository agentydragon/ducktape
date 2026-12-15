//! The analysis artifact: the program-wide (S2) and per-chunk (S3) analysis
//! output of a run, encoded independently of the process that computed it,
//! behind a header naming what it was computed from (rust_pipeline/docs/bazel_integration.md).
//!
//! Layout: the header's byte length (`u32`, little-endian), the header as
//! named MessagePack, then the body as `analysis_codec` output. The header
//! reads without parsing any chunk, so a run stage can check it before it
//! re-parses the sources the body's contexts refer to.
//!
//! The artifact holds the `ProgramSummary` once. Each chunk's
//! `AnalysisInputs` derive from it and the source-analysis projection; storing them
//! instead would repeat the program-wide census per chunk (1.77 GB on the
//! Claude CLI).

use std::borrow::Cow;
use std::collections::BTreeMap;

use analysis::facts::saved::SavedChunkFactAnalysis;
use analysis::facts::statement_facts::ChunkFactAnalysis;
use analysis_codec::ContextOrdinals;
use anyhow::{Context, Result, ensure};
use purity::saved::{PuritySnapshot, RestoredPurities};
use serde::{Deserialize, Serialize};

use super::ExportReentryReport;
use super::program_summary::ProgramSummary;
use super::saved_program_summary::SavedProgramSummary;

/// What an artifact was computed from; a reader recomputes it and refuses an
/// artifact whose header differs.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AnalysisArtifactHeader {
    pub analysis_engine_sha256: String,
    /// `AnalysisSpec::encode` of the analysed projection, kept whole so a
    /// mismatch can name what differs.
    pub projection: Vec<u8>,
    /// Parser-input SHA-256 of each analyzed chunk, by chunk name.
    pub chunk_sources: BTreeMap<String, String>,
}

pub struct AnalysisArtifactBody {
    pub program_summary: ProgramSummary,
    pub export_reentry: BTreeMap<String, ExportReentryReport>,
    pub chunks: BTreeMap<String, ChunkFactAnalysis>,
}

/// The top-level body and program summary select their saved representations
/// here instead of implementing Serde on the runtime containers.
#[derive(Serialize, Deserialize)]
struct SavedAnalysisBody<'a> {
    // Native protobuf; verdict fields below contain indices into this table.
    purity_graph: Vec<u8>,
    program_summary: SavedProgramSummary<'a>,
    export_reentry: Cow<'a, BTreeMap<String, ExportReentryReport>>,
    chunks: BTreeMap<String, SavedChunkFactAnalysis<'a>>,
}

impl<'a> SavedAnalysisBody<'a> {
    fn snapshot(body: &'a AnalysisArtifactBody, ordinals: &ContextOrdinals) -> Result<Self> {
        let mut purities = PuritySnapshot::default();
        let program_summary =
            SavedProgramSummary::snapshot(&body.program_summary, ordinals, &mut purities)?;
        let chunks = body
            .chunks
            .iter()
            .map(|(name, chunk)| {
                Ok((
                    name.clone(),
                    SavedChunkFactAnalysis::snapshot(chunk, ordinals, &mut purities)?,
                ))
            })
            .collect::<Result<_>>()?;
        Ok(Self {
            purity_graph: purities.encode(),
            program_summary,
            export_reentry: Cow::Borrowed(&body.export_reentry),
            chunks,
        })
    }

    fn restore(self, ordinals: &ContextOrdinals) -> Result<AnalysisArtifactBody> {
        let purities = RestoredPurities::decode(&self.purity_graph)?;
        Ok(AnalysisArtifactBody {
            program_summary: self.program_summary.restore(ordinals, &purities)?,
            export_reentry: self.export_reentry.into_owned(),
            chunks: self
                .chunks
                .into_iter()
                .map(|(name, chunk)| Ok((name, chunk.restore(ordinals, &purities)?)))
                .collect::<Result<_>>()?,
        })
    }
}

/// `ordinals` numbers the contexts of every module the analysis read; a
/// reader passes the same modules, parsed in its own process.
pub fn write_artifact(
    header: &AnalysisArtifactHeader,
    body: &AnalysisArtifactBody,
    ordinals: &ContextOrdinals,
) -> Result<Vec<u8>> {
    let mut bytes = vec![0; 4];
    header.serialize(&mut rmp_serde::Serializer::new(&mut bytes).with_struct_map())?;
    let header_len = u32::try_from(bytes.len() - 4)?;
    bytes[..4].copy_from_slice(&header_len.to_le_bytes());
    let saved = SavedAnalysisBody::snapshot(body, ordinals)?;
    analysis_codec::encode(&saved, &mut bytes)?;
    Ok(bytes)
}

/// The header and the still-encoded body.
pub fn read_header(bytes: &[u8]) -> Result<(AnalysisArtifactHeader, &[u8])> {
    let (length, rest) = bytes
        .split_first_chunk::<4>()
        .context("analysis artifact is shorter than its header length")?;
    let length = usize::try_from(u32::from_le_bytes(*length))?;
    ensure!(
        rest.len() >= length,
        "analysis artifact header claims {length} bytes, {} remain",
        rest.len()
    );
    let (header, body) = rest.split_at(length);
    Ok((rmp_serde::from_slice(header)?, body))
}

pub fn read_body(body: &[u8], ordinals: &ContextOrdinals) -> Result<AnalysisArtifactBody> {
    let saved: SavedAnalysisBody<'_> = analysis_codec::decode(body)?;
    saved.restore(ordinals)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::test_support::{collect_test_program_summary, test_bundle_parsed_in};
    use analysis_vocabulary::inputs::AnalysisInputs;
    use artifact::ChunkBundle;
    use js_chunk::JsFile;
    use std::process::Command;
    use swc_common::{GLOBALS, Globals};

    /// Imports, a closure-local binding shadowing a top-level one, and a
    /// callback through an imported function, so the facts carry top-level,
    /// inner-scope and unresolved contexts.
    const CHUNKS: &[(&str, &str)] = &[
        (
            "static/app",
            "import { counter as shared, wrap, effect } from '../peer/peer.js';\n\
             const counter = shared + 1;\n\
             function increment() { let counter = 1; return counter; }\n\
             const firstEffect = effect();\n\
             const secondEffect = effect();\n\
             export const wrapped = wrap(() => counter + increment());\n\
             window.app = wrapped;",
        ),
        (
            "static/peer",
            "export const counter = 41;\n\
             export function wrap(callback) { const inner = () => callback(); return inner; }\n\
             export function effect() { console.log('effect'); }",
        ),
    ];

    fn modules(artifact: &ChunkBundle) -> impl Iterator<Item = &swc_ecma_ast::Module> {
        artifact.chunks.iter().map(|chunk| {
            &chunk
                .js
                .get_file(&chunk.js.entry_file)
                .and_then(JsFile::ast)
                .expect("retained entry AST")
                .module
        })
    }

    fn analyze(artifact: &ChunkBundle) -> AnalysisArtifactBody {
        let mut assertion = spec::ChunkExportPurity::default();
        assertion.pure_exports.insert("wrap".to_string());
        let assertions = BTreeMap::from([("static/peer".to_string(), assertion)]);
        let program_summary = collect_test_program_summary(artifact, &assertions);
        let chunks = artifact
            .chunks
            .iter()
            .zip(modules(artifact))
            .map(|(chunk, module)| {
                let name = artifact.chunk_table.name(chunk.chunk_id).to_string();
                let inputs = AnalysisInputs {
                    imported_purities: program_summary
                        .bindings
                        .get(&name)
                        .cloned()
                        .unwrap_or_default(),
                    stable_imports: program_summary
                        .stable_imports
                        .get(&name)
                        .cloned()
                        .unwrap_or_default(),
                    ..AnalysisInputs::default()
                };
                let facts = analyze::analyze_chunk(module, &inputs, None);
                (name, facts)
            })
            .collect();
        AnalysisArtifactBody {
            program_summary,
            export_reentry: BTreeMap::new(),
            chunks,
        }
    }

    fn header() -> AnalysisArtifactHeader {
        AnalysisArtifactHeader {
            analysis_engine_sha256: "engine-digest-fixture".to_string(),
            projection: b"projection-fixture".to_vec(),
            chunk_sources: CHUNKS
                .iter()
                .map(|(name, _)| (name.to_string(), format!("{name}-digest-fixture")))
                .collect(),
        }
    }

    /// The summary owns the imported verdict; both statement causes must
    /// reference that same node after restoration, across the saved boundary.
    fn assert_shared_imported_cause(body: &AnalysisArtifactBody) {
        let imported = &body.program_summary.bindings["static/app"]["effect"];
        for name in ["firstEffect", "secondEffect"] {
            let fact = body.chunks["static/app"]
                .facts
                .iter()
                .find(|fact| fact.declared.iter().any(|binding| binding.0 == name))
                .expect("fixture statement");
            let analysis_vocabulary::purity::Purity::NotPure { reasons } = &fact.purity else {
                panic!("effect call must be impure");
            };
            assert!(
                reasons.iter().any(|reason| reason
                    .cause
                    .as_ref()
                    .is_some_and(|cause| std::sync::Arc::ptr_eq(cause, imported))),
                "{name} lost its shared imported cause"
            );
        }
    }

    /// The lessons-learned round trip: encode in one `Globals`, re-parse in a
    /// fresh one whose contexts are numbered differently, decode, and get
    /// exactly the facts a fresh analysis there computes.
    #[test]
    fn decodes_into_a_fresh_globals() {
        let (bytes, debug_first) = GLOBALS.set(&Globals::new(), || {
            let artifact = test_bundle_parsed_in(CHUNKS, &[0, 1]);
            let body = analyze(&artifact);
            assert_shared_imported_cause(&body);
            let ordinals = ContextOrdinals::new(modules(&artifact));
            (
                write_artifact(&header(), &body, &ordinals).expect("encode"),
                format!("{:?}", body.chunks),
            )
        });
        GLOBALS.set(&Globals::new(), || {
            // Parsing a module first and the chunks in reverse shifts every
            // context number away from the first `Globals`.
            js_ast::parse_js_module("shift.js", "let a = () => { let b; };").expect("parses");
            let artifact = test_bundle_parsed_in(CHUNKS, &[1, 0]);
            let fresh = analyze(&artifact);
            let ordinals = ContextOrdinals::new(modules(&artifact));
            let (read, body) = read_header(&bytes).expect("header");
            assert_eq!(read, header());
            let decoded = read_body(body, &ordinals).expect("decode");
            assert_shared_imported_cause(&decoded);
            let debug_fresh = format!("{:?}", fresh.chunks);
            assert_ne!(debug_fresh, debug_first, "contexts are renumbered");
            assert_eq!(format!("{:?}", decoded.chunks), debug_fresh);
            assert_eq!(
                write_artifact(&header(), &decoded, &ordinals).expect("re-encode"),
                write_artifact(&header(), &fresh, &ordinals).expect("encode fresh"),
            );
        });
    }

    #[test]
    fn saved_statement_requires_explicit_synchronous_prefix_effects() {
        GLOBALS.set(&Globals::new(), || {
            let source = js_ast::parse_js_module("app.js", "export const value = 1;")
                .expect("parse fixture");
            let facts = analyze::analyze_chunk(&source.module, &AnalysisInputs::default(), None);
            let ordinals = ContextOrdinals::new([&source.module]);
            let mut purities = PuritySnapshot::default();
            let saved = SavedChunkFactAnalysis::snapshot(&facts, &ordinals, &mut purities)
                .expect("snapshot");
            let mut encoded = serde_json::to_value(saved).expect("serialize saved chunk");
            serde_json::from_value::<SavedChunkFactAnalysis<'_>>(encoded.clone())
                .expect("complete facts decode");
            encoded["facts"][0]
                .as_object_mut()
                .expect("statement facts are a map")
                .remove("synchronous_prefix_effects")
                .expect("field is serialized");
            assert!(serde_json::from_value::<SavedChunkFactAnalysis<'_>>(encoded).is_err());
        });
    }

    const CHILD_OUTPUT: &str = "ANALYSIS_ARTIFACT_TEST_OUTPUT";
    const CHILD_REVERSE: &str = "ANALYSIS_ARTIFACT_TEST_REVERSE";

    /// Child half of `fresh_processes_write_identical_bytes`: analyzes the
    /// fixture and writes the artifact and its raw binding encoding.
    #[test]
    #[ignore = "run by fresh_processes_write_identical_bytes"]
    fn write_fixture_artifact() {
        let output = std::path::PathBuf::from(std::env::var(CHILD_OUTPUT).expect(CHILD_OUTPUT));
        let order: &[usize] = if std::env::var_os(CHILD_REVERSE).is_some() {
            &[1, 0]
        } else {
            &[0, 1]
        };
        js_ast::with_swc_globals(|| {
            let artifact = test_bundle_parsed_in(CHUNKS, order);
            let body = analyze(&artifact);
            let ordinals = ContextOrdinals::new(modules(&artifact));
            std::fs::write(
                output.with_extension("dba"),
                write_artifact(&header(), &body, &ordinals).expect("encode"),
            )
            .expect("write artifact");
            std::fs::write(
                output.with_extension("raw"),
                rmp_serde::to_vec_named(
                    &body
                        .chunks
                        .iter()
                        .map(|(name, chunk)| {
                            (
                                name,
                                chunk
                                    .facts
                                    .iter()
                                    .map(|fact| &fact.declared)
                                    .collect::<Vec<_>>(),
                            )
                        })
                        .collect::<BTreeMap<_, _>>(),
                )
                .expect("raw encode"),
            )
            .expect("write raw encoding");
        });
    }

    #[test]
    fn fresh_processes_write_identical_bytes() {
        let dir = std::path::PathBuf::from(std::env::var("TEST_TMPDIR").expect("TEST_TMPDIR"));
        let run = |name: &str, reverse: bool| {
            let output = dir.join(name);
            let mut command = Command::new(std::env::current_exe().expect("test binary"));
            command
                .args([
                    "--exact",
                    "analysis_artifact::tests::write_fixture_artifact",
                    "--ignored",
                ])
                .env(CHILD_OUTPUT, &output);
            if reverse {
                command.env(CHILD_REVERSE, "1");
            }
            let status = command.status().expect("run child test");
            assert!(status.success(), "child {name} failed");
            (
                std::fs::read(output.with_extension("dba")).expect("artifact"),
                std::fs::read(output.with_extension("raw")).expect("raw encoding"),
            )
        };
        let (first, first_raw) = run("forward", false);
        let (second, second_raw) = run("reverse", true);
        assert_ne!(first_raw, second_raw, "parse order changes raw contexts");
        assert_eq!(first, second);
    }
}

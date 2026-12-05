use std::collections::{BTreeMap, BTreeSet};

use anyhow::Result;
use rayon::prelude::*;
use swc_common::GLOBALS;

use artifact::{ChunkArtifact, ChunkBundle, SourceProgram};
use js_chunk::{CANONICAL_CHUNK_ENTRY_FILE, LoadedJsChunks};
use parse_chunks::{ParsedChunk, ParsedChunks, parse_js_chunks};
use program_analysis::{analyze_program_shallow, build_chunk_manifest_from_analysis};
use source_identity::ChunkTable;
use spec::vendor_marks::VendorMark;

/// `materialized_chunk_ids` is `TransformSpec::materialize_chunk_ids`: the
/// chunks whose modules are planned keep their AST, and their static import
/// closure keeps read-only syntax for program analysis. `analysis_provider_chunk_ids`
/// independently retains original ASTs for source-premise providers, including
/// providers inside the import closure that are not materialized.
pub fn prepare_js_chunks(
    materialized_chunk_ids: &BTreeSet<String>,
    analysis_provider_chunk_ids: &BTreeSet<String>,
    vendor: &BTreeMap<String, VendorMark>,
    loaded: LoadedJsChunks,
) -> Result<SourceProgram> {
    let ParsedChunks {
        chunks,
        chunk_table,
    } = parse_js_chunks(loaded)?;

    // Collect shallow manifest/rewrite facts. Rayon workers don't inherit
    // the caller's `swc_common::GLOBALS` scope, so re-set it per worker.
    let analyzed_chunks = GLOBALS.with(|globals| {
        chunks
            .into_par_iter()
            .map(|chunk| GLOBALS.set(globals, || prepare_chunk(chunk, &chunk_table)))
            .collect::<Vec<_>>()
    });

    // Retain emission syntax for planned chunks, vendor targets and chunks
    // with rewritable specifiers, using the existing shallow analysis.
    let mut emission_asts = materialized_chunk_ids.clone();
    emission_asts.extend(
        vendor
            .keys()
            .filter_map(|path| path.strip_suffix(".js").map(str::to_owned)),
    );
    let chunks = analyzed_chunks
        .into_iter()
        .map(|(chunk, has_rewritable_specifier)| {
            if has_rewritable_specifier {
                emission_asts.insert(chunk_table.name(chunk.chunk_id).to_owned());
            }
            chunk
        })
        .collect();
    let artifact = ChunkBundle {
        chunks,
        chunk_table,
    };

    SourceProgram::new(artifact)?.retain_entry_asts(
        materialized_chunk_ids,
        analysis_provider_chunk_ids,
        &emission_asts,
    )
}

fn prepare_chunk(chunk: ParsedChunk, chunk_table: &ChunkTable) -> (ChunkArtifact, bool) {
    let chunk_name = chunk_table.name(chunk.chunk_id);
    let analysis = analyze_program_shallow(&chunk.parsed);
    let has_rewritable_specifier = analysis.has_rewritable_specifier;
    let manifest = build_chunk_manifest_from_analysis(
        chunk_name,
        CANONICAL_CHUNK_ENTRY_FILE,
        &chunk.source_path,
        analysis,
    );
    (
        ChunkArtifact {
            chunk_id: chunk.chunk_id,
            js: chunk.into_js_chunk(chunk_name),
            analysis: manifest,
        },
        has_rewritable_specifier,
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use js_chunk::JsFile;
    use std::fs;

    #[test]
    fn source_premise_provider_retention_is_independent_of_materialization() {
        js_ast::with_swc_globals(|| {
            let root = tempfile::TempDir::new().unwrap();
            let source = "// original parser input\nexport function reader() { return 7; }\n";
            fs::write(root.path().join("provider.js"), source).unwrap();
            fs::write(root.path().join("neighbor.js"), "export const value = 7;").unwrap();
            let list = root.path().join("js-files.txt");
            fs::write(&list, "provider.js\nneighbor.js\n").unwrap();
            let spec: spec::TransformSpec = serde_yaml::from_str(concat!(
                "inputs: {input_root: '.', js_list_path: js-files.txt}\n",
                "chunk_analysis_options:\n",
                "  provider:\n",
                "    no_accessor_install_callables:\n",
                "      - source_match:\n",
                "          match: 'export function reader() { return 7; }'\n",
                "          bindings: [reader]\n",
            ))
            .unwrap();
            assert!(spec.materialize_chunk_ids().is_empty());
            let providers = spec.source_premise_chunk_ids();
            assert_eq!(providers, BTreeSet::from(["provider".to_string()]));
            for retain_provider in [false, true] {
                let loaded = js_chunk::load_js_chunks(root.path(), &list).unwrap();
                let retained = if retain_provider {
                    providers.clone()
                } else {
                    BTreeSet::new()
                };
                let prepared = prepare_js_chunks(
                    &spec.materialize_chunk_ids(),
                    &retained,
                    &spec.vendor,
                    loaded,
                )
                .unwrap();
                let artifact = prepared.artifact();
                for chunk in &artifact.chunks {
                    let name = artifact.chunk_table.name(chunk.chunk_id);
                    let file = chunk.js.get_file(CANONICAL_CHUNK_ENTRY_FILE).unwrap();
                    assert_eq!(
                        file.ast().is_some(),
                        retain_provider && name == "provider",
                        "{name}"
                    );
                    if let Some(parsed) = file.ast() {
                        assert_eq!(parsed.source_text(), source);
                        assert_eq!(file.source(), Some(source));
                        assert_eq!(file.render_source().unwrap(), source);
                        let mut mutated = file.clone();
                        mutated.ast_mut().unwrap().module.body.clear();
                        assert!(mutated.source().is_none());
                        assert!(!mutated.render_source().unwrap().contains("reader"));
                        assert_eq!(file.render_source().unwrap(), source);
                        let (parts, mut parsed) = file.clone().into_ast_parts().unwrap();
                        parsed.module.body.clear();
                        let reconstructed = JsFile::from_ast_parts(parts, parsed);
                        assert!(reconstructed.source().is_none());
                        assert!(!reconstructed.render_source().unwrap().contains("reader"));
                    }
                }
                // Both source-to-emission paths restore pass-through source
                // storage before eager mutation passes can enroll the provider.
                let emissions = [
                    artifact::EmissionFiles::new(artifact.clone()).unwrap(),
                    artifact::EmissionFiles::from_prepared(prepared),
                ];
                for emission in emissions {
                    for chunk in &emission.files().chunks {
                        let name = emission.files().chunk_table.name(chunk.chunk_id);
                        let file = chunk.js.get_file(CANONICAL_CHUNK_ENTRY_FILE).unwrap();
                        assert!(file.ast().is_none(), "{name}");
                        if name == "provider" {
                            assert_eq!(file.render_source().unwrap(), source);
                        }
                    }
                }
            }
        });
    }

    // Retention is an internal storage invariant, not observable in emitted JS.
    // Load real source files through the normal loader and fused preparation.
    #[test]
    fn vendor_neighbors_retain_ast_only_for_their_own_work() {
        js_ast::with_swc_globals(|| {
            let root = tempfile::TempDir::new().unwrap();
            for (name, source) in [
                (
                    "vendor.js",
                    "import { helper } from './helper.js'; export const value = helper();",
                ),
                ("helper.js", "export const helper = () => 7;"),
                (
                    "caller.js",
                    "import { value } from './vendor.js'; console.log(value);",
                ),
                ("forward.js", "export { value } from './vendor.js';"),
                (
                    "dynamic.js",
                    "export const load = () => import('./vendor.js');",
                ),
            ] {
                fs::write(root.path().join(name), source).unwrap();
            }
            let list = root.path().join("js-files.txt");
            fs::write(
                &list,
                "vendor.js\nhelper.js\ncaller.js\nforward.js\ndynamic.js\n",
            )
            .unwrap();
            let spec: spec::TransformSpec = serde_yaml::from_str(
                "inputs: {input_root: '.', js_list_path: js-files.txt}\nvendor:\n  vendor.js: {identity: fixture, level: swap, package: fixture-package, version: 1.0.0, subpath: index.js}\n",
            ).unwrap();
            let loaded = js_chunk::load_js_chunks(root.path(), &list).unwrap();
            let prepared = prepare_js_chunks(
                &spec.materialize_chunk_ids(),
                &spec.source_premise_chunk_ids(),
                &spec.vendor,
                loaded,
            )
            .unwrap();
            let emission = artifact::EmissionFiles::from_prepared(prepared.clone());
            for artifact in [prepared.artifact(), emission.files()] {
                for chunk in &artifact.chunks {
                    let name = artifact.chunk_table.name(chunk.chunk_id);
                    let has_ast = chunk
                        .js
                        .get_file(CANONICAL_CHUNK_ENTRY_FILE)
                        .unwrap()
                        .ast()
                        .is_some();
                    assert_eq!(has_ast, name != "helper", "{name}");
                }
            }
        });
    }
}

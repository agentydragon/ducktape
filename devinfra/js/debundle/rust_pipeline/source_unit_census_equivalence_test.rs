//! The selector resolver's narrow source-unit census must agree with the
//! analysis collector it replaced: same units, kinds and declarations, and
//! each unit's referenced top-level bindings equal to the union of the
//! collector's read and rebind buckets.

use std::collections::BTreeSet;
use std::fs;
use std::path::{Path, PathBuf};

use analysis::facts::analyze::collect_chunk_source_facts;
use runfiles::{Runfiles, rlocation};
use serde::Deserialize;
use source_unit_census::{collect_source_unit_references, source_unit_census};
use swc_ecma_ast::Id;

/// Returns whether `source` parsed; the corpus includes inputs the debundler
/// must reject at parse, which reach neither census.
fn census_matches_collector(name: &str, source: String) -> bool {
    js_ast::with_swc_globals(|| {
        let Ok(parsed) = js_ast::parse_js_module(name, source) else {
            return false;
        };
        let facts = collect_chunk_source_facts(&parsed.module, None).per_statement;
        let census = source_unit_census(&parsed.module.body);
        let references = collect_source_unit_references(&parsed.module.body, &census);
        assert_eq!(census.len(), facts.len(), "{name}: source-unit count");
        assert_eq!(references.len(), facts.len(), "{name}: reference count");
        let top_level = facts
            .iter()
            .flat_map(|unit| unit.declared.iter().cloned())
            .collect::<BTreeSet<Id>>();
        for (unit, facts) in census.iter().zip(&facts) {
            let ordinal = unit.ordinal;
            assert_eq!(unit.ordinal, facts.ordinal, "{name}");
            assert_eq!(unit.kind, facts.kind, "{name} unit {ordinal}: kind");
            assert_eq!(
                unit.declared, facts.declared,
                "{name} unit {ordinal}: declared"
            );
            let union = [
                &facts.reads.eager,
                &facts.reads.lazy,
                &facts.reads.first_order_lazy,
                &facts.rebinds.eager,
                &facts.rebinds.lazy,
                &facts.rebinds.first_order_lazy,
            ]
            .into_iter()
            .flatten()
            .filter(|id| top_level.contains(*id))
            .cloned()
            .collect::<BTreeSet<_>>();
            assert_eq!(
                references[ordinal.0], union,
                "{name} unit {ordinal}: referenced top-level bindings"
            );
        }
        true
    })
}

#[derive(Deserialize)]
struct CorpusFile {
    path: PathBuf,
    runfile: String,
}

fn is_js(path: &Path) -> bool {
    path.extension()
        .is_some_and(|extension| extension == "js" || extension == "mjs")
}

#[test]
fn census_matches_collector_on_the_e2e_corpus() {
    let runfiles = Runfiles::create().unwrap();
    let manifest = std::env::var("DEBUNDLE_TEST_CORPUS_MANIFEST").unwrap();
    let manifest = rlocation!(runfiles, &manifest).unwrap();
    let files: Vec<CorpusFile> = serde_json::from_slice(&fs::read(manifest).unwrap()).unwrap();
    let mut checked = 0;
    for file in files.iter().filter(|file| is_js(&file.path)) {
        let path = rlocation!(runfiles, &file.runfile).unwrap();
        checked += usize::from(census_matches_collector(
            &file.path.display().to_string(),
            fs::read_to_string(path).unwrap(),
        ));
    }
    assert!(checked > 0, "the e2e corpus has JavaScript inputs");
}

#[test]
fn census_matches_collector_on_excalidraw() {
    let runfiles = Runfiles::create().unwrap();
    let outputs = std::env::var("EXCALIDRAW_OUTPUTS").unwrap();
    let bundle = outputs
        .split(' ')
        .find(|path| path.ends_with("/bundle"))
        .expect("Excalidraw outputs include the bundle directory");
    let mut pending = vec![rlocation!(runfiles, bundle).unwrap()];
    let mut checked = 0;
    while let Some(directory) = pending.pop() {
        for entry in fs::read_dir(directory).unwrap() {
            let path = entry.unwrap().path();
            if path.is_dir() {
                pending.push(path);
            } else if is_js(&path) {
                assert!(
                    census_matches_collector(
                        &path.display().to_string(),
                        fs::read_to_string(&path).unwrap(),
                    ),
                    "{} parses",
                    path.display()
                );
                checked += 1;
            }
        }
    }
    assert!(checked > 0, "Excalidraw has chunks");
}

/// Syntax the collector walks unusually: export specifiers, write-only
/// targets, declaration names, deferred bodies and class-member positions.
#[test]
fn census_matches_collector_on_edge_syntax() {
    assert!(census_matches_collector(
        "edge.js",
        r#"
            var a = 1, b = 2;
            function f() { a = 3; return b; }
            class C extends f { static s = a; x = b; get g() { return f; } set h(v) { b = v; } [a]() {} }
            for (var a of [b]) {}
            [a, { k: b }] = [f, C];
            a++;
            const named = function a() { return a; };
            export { a, f as g };
            export default class { m() { return C; } }
            var a;
            "#
        .to_string(),
    ));
}

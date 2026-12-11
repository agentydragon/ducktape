//! Prepared chunk bundles with their analysis manifests, and the
//! source-import indexes the reconstruction pipeline builds over them. The
//! chunk and file structures live in `js_chunk`; path rules in `paths`.

use source_identity::{ChunkId, ChunkTable};
use std::collections::{HashMap, HashSet};

use anyhow::{Context, Result, bail};

use js_chunk::{FileRole, JsChunk};
use paths::{
    is_path_specifier, join_module_path, module_path_dirname, normalize_module_path,
    resolve_chunk_source_path_reference,
};
use reports::{ChunkAnalysisReport, ImportRecord, ImportSpecifierKind};

mod emission_files;
pub mod export_policies;
mod indexed_files;
pub mod metrics;
pub mod reports;
pub mod runtime_resources;
mod source_program;
pub use emission_files::EmissionFiles;
pub use source_program::{
    SourceProgram, chunk_runtime_entry, ensure_commuting_statements_materialize,
    normalized_chunk_ids, prune_artifact_to_chunk_ids, selected_static_import_closure,
};

#[derive(Clone)]
pub struct ChunkBundle {
    pub chunks: Vec<ChunkArtifact>,
    pub chunk_table: ChunkTable,
}

#[derive(Clone)]
pub struct ChunkArtifact {
    pub chunk_id: ChunkId,
    pub js: JsChunk,
    pub analysis: ChunkAnalysisReport,
}

impl ChunkBundle {
    pub fn list_chunk_ids(&self) -> Vec<ChunkId> {
        self.chunks.iter().map(|chunk| chunk.chunk_id).collect()
    }

    pub fn has_chunk(&self, chunk_id: ChunkId) -> bool {
        self.find_chunk(chunk_id).is_some()
    }

    pub fn find_chunk(&self, chunk_id: ChunkId) -> Option<&ChunkArtifact> {
        self.chunks.iter().find(|chunk| chunk.chunk_id == chunk_id)
    }

    /// The loaded chunk whose chunk-table entry carries this name. The table
    /// already indexes names to IDs, so this is the lookup behind
    /// `chunks.iter().find(|c| chunk_table.name(c.chunk_id) == name)`, which
    /// every provider-input path repeated while naming its own failure.
    pub fn chunk_named(&self, name: &str) -> Option<&ChunkArtifact> {
        self.chunk_table
            .get(name)
            .and_then(|id| self.find_chunk(id))
    }

    pub fn chunk(&self, chunk_id: ChunkId) -> Result<&ChunkArtifact> {
        self.find_chunk(chunk_id)
            .with_context(|| format!("missing artifact chunk {}", self.chunk_table.name(chunk_id)))
    }

    fn find_chunk_mut(&mut self, chunk_id: ChunkId) -> Option<&mut ChunkArtifact> {
        self.chunks
            .iter_mut()
            .find(|chunk| chunk.chunk_id == chunk_id)
    }

    fn chunk_mut(&mut self, chunk_id: ChunkId) -> Result<&mut ChunkArtifact> {
        let chunk_name = self.chunk_table.name(chunk_id).to_string();
        self.find_chunk_mut(chunk_id)
            .with_context(|| format!("missing artifact chunk {chunk_name}"))
    }

    pub fn js_chunk(&self, chunk_id: ChunkId) -> Result<&JsChunk> {
        Ok(&self.chunk(chunk_id)?.js)
    }

    pub fn js_chunk_mut(&mut self, chunk_id: ChunkId) -> Result<&mut JsChunk> {
        Ok(&mut self.chunk_mut(chunk_id)?.js)
    }

    pub fn retain_chunks(&mut self, mut keep: impl FnMut(ChunkId) -> bool) {
        self.chunks.retain(|chunk| keep(chunk.chunk_id));
    }

    pub fn source_import_resolver<'a>(
        &'a self,
        indexes: &'a ArtifactIndexes,
    ) -> ArtifactSourceImportResolver<'a> {
        ArtifactSourceImportResolver {
            chunk_table: &self.chunk_table,
            indexes,
        }
    }
}

#[derive(Debug, Clone, Copy, Eq, PartialEq)]
pub enum ImportReferenceKind {
    ArtifactPath,
    SourcePath,
}

#[derive(Debug, Clone)]
pub struct ResolvedImportReference {
    pub kind: ImportReferenceKind,
    pub target_chunk_id: ChunkId,
    pub target_file: String,
    pub target_path: String,
}

#[derive(Debug, Clone)]
pub struct ResolvedManifestImport {
    pub caller_chunk_id: ChunkId,
    pub caller_file: String,
    pub source: String,
    pub target: ResolvedImportReference,
    pub named_imports: Vec<String>,
}

pub struct ArtifactSourceImportResolver<'a> {
    chunk_table: &'a ChunkTable,
    indexes: &'a ArtifactIndexes,
}

impl ArtifactSourceImportResolver<'_> {
    pub fn resolve(
        &self,
        source: &str,
        caller_chunk_id: ChunkId,
        caller_file: &str,
    ) -> Option<(String, String, String)> {
        // This caller resolves source paths only; runtime imports additionally
        // prefer already-emitted output paths. Share source resolution, not that
        // distinct precedence policy.
        let resolved = self.indexes.resolve_source_path_reference(
            source,
            caller_chunk_id,
            caller_file,
            self.chunk_table,
        )?;
        Some((
            self.chunk_table.name(resolved.target_chunk_id).to_string(),
            resolved.target_file,
            resolved.target_path,
        ))
    }
}

#[derive(Debug, Clone)]
pub struct ArtifactIndexes {
    output_path_index: HashMap<String, (ChunkId, String)>,
    source_chunk_index: HashMap<String, ChunkId>,
    chunk_source_paths: HashMap<ChunkId, String>,
    file_source_paths: HashMap<(ChunkId, String), String>,
    entry_files: HashMap<ChunkId, String>,
    manifest_imports_by_target_chunk: HashMap<ChunkId, Vec<ResolvedManifestImport>>,
}

impl ArtifactIndexes {
    pub fn build(artifact: &ChunkBundle) -> Result<Self> {
        let mut seen_chunk_ids = HashSet::new();
        let mut output_path_index = HashMap::new();
        let mut source_chunk_index = HashMap::new();
        let mut chunk_source_paths = HashMap::new();
        let mut file_source_paths = HashMap::new();
        let mut entry_files = HashMap::new();

        for (index, chunk_artifact) in artifact.chunks.iter().enumerate() {
            let chunk_id = chunk_artifact.chunk_id;
            let chunk_name = artifact.chunk_table.name(chunk_id);
            if !seen_chunk_ids.insert(chunk_id) {
                bail!("Duplicate chunk id {chunk_name} at index {index}");
            }
            let chunk = &chunk_artifact.js;
            if let Some(entry) = chunk_artifact.entry_path() {
                entry_files.insert(chunk_id, entry.to_string());
            }
            let source_path = chunk_artifact.analysis.source_path.clone();
            if let Some(existing) = source_chunk_index.insert(source_path.clone(), chunk_id) {
                bail!(
                    "Duplicate chunk sourcePath {source_path}: {} and {}",
                    artifact.chunk_table.name(existing),
                    chunk_name
                );
            }
            chunk_source_paths.insert(chunk_id, source_path);
            for file in chunk.ordered_files() {
                let file_path = &file.path;
                let key = (chunk_id, file_path.clone());
                file_source_paths.insert(key.clone(), file.metadata.source_path.clone());
                let output_path = join_module_path(&[chunk_name, file_path]);
                if let Some(existing) = output_path_index.insert(output_path.clone(), key) {
                    bail!(
                        "Duplicate artifact output path {output_path}: {}/{} and {}/{}",
                        artifact.chunk_table.name(existing.0),
                        existing.1,
                        chunk_name,
                        file_path
                    );
                }
            }
        }

        let mut indexes = Self {
            output_path_index,
            source_chunk_index,
            chunk_source_paths,
            file_source_paths,
            entry_files,
            manifest_imports_by_target_chunk: HashMap::new(),
        };
        indexes.index_manifest_imports(artifact);
        Ok(indexes)
    }

    fn resolve_artifact_output_reference(
        &self,
        source: &str,
        caller_chunk_name: &str,
        caller_file: &str,
    ) -> Option<ResolvedImportReference> {
        if source.is_empty() || !source.starts_with('.') {
            return None;
        }
        let caller_dir =
            join_module_path(&[caller_chunk_name, module_path_dirname(caller_file).as_str()]);
        let resolved_path =
            normalize_module_path(&join_module_path(&[caller_dir.as_str(), source])).ok()?;
        let (target_chunk_id, target_file) = self.output_path_index.get(&resolved_path)?;
        Some(ResolvedImportReference {
            kind: ImportReferenceKind::ArtifactPath,
            target_chunk_id: *target_chunk_id,
            target_file: target_file.clone(),
            target_path: resolved_path,
        })
    }

    pub fn resolve_runtime_import_reference(
        &self,
        source: &str,
        caller_chunk_id: ChunkId,
        caller_file: &str,
        chunk_table: &ChunkTable,
    ) -> Option<ResolvedImportReference> {
        let caller_chunk_name = chunk_table.name(caller_chunk_id);
        self.resolve_artifact_output_reference(source, caller_chunk_name, caller_file)
            .or_else(|| {
                self.resolve_source_path_reference(
                    source,
                    caller_chunk_id,
                    caller_file,
                    chunk_table,
                )
            })
    }

    fn resolve_source_path_reference(
        &self,
        source: &str,
        caller_chunk_id: ChunkId,
        caller_file: &str,
        chunk_table: &ChunkTable,
    ) -> Option<ResolvedImportReference> {
        if !is_path_specifier(source) {
            return None;
        }
        let caller_source_path = self
            .file_source_paths
            .get(&(caller_chunk_id, caller_file.to_string()))
            .or_else(|| self.chunk_source_paths.get(&caller_chunk_id))?;
        let imported_source_path = resolve_chunk_source_path_reference(source, caller_source_path)?;
        let target_chunk_id = self.source_chunk_index.get(&imported_source_path)?;
        let target_entry_file = self.entry_files.get(target_chunk_id)?.clone();
        let target_chunk_name = chunk_table.name(*target_chunk_id);
        let path = join_module_path(&[target_chunk_name, &target_entry_file]);
        Some(ResolvedImportReference {
            kind: ImportReferenceKind::SourcePath,
            target_chunk_id: *target_chunk_id,
            target_file: target_entry_file,
            target_path: path,
        })
    }

    pub fn manifest_imports_targeting_chunk(
        &self,
        target_chunk_id: ChunkId,
    ) -> impl Iterator<Item = &ResolvedManifestImport> {
        self.manifest_imports_by_target_chunk
            .get(&target_chunk_id)
            .into_iter()
            .flat_map(|imports| imports.iter())
    }

    fn index_manifest_imports(&mut self, artifact: &ChunkBundle) {
        for chunk in &artifact.chunks {
            let caller_chunk_id = chunk.chunk_id;
            let caller_file = chunk.analysis.entry_file.clone();
            for import in &chunk.analysis.imports {
                let Some(target) = self.resolve_runtime_import_reference(
                    &import.source,
                    caller_chunk_id,
                    &caller_file,
                    &artifact.chunk_table,
                ) else {
                    continue;
                };
                let record = ResolvedManifestImport {
                    caller_chunk_id,
                    caller_file: caller_file.clone(),
                    source: import.source.clone(),
                    target,
                    named_imports: named_manifest_imports(import),
                };
                self.manifest_imports_by_target_chunk
                    .entry(record.target.target_chunk_id)
                    .or_default()
                    .push(record);
            }
        }
    }
}

/// The manifest index records only named imported bindings, not source lines
/// or default/namespace import locals.
fn named_manifest_imports(import: &ImportRecord) -> Vec<String> {
    import
        .specifiers
        .iter()
        .filter(|specifier| specifier.kind == ImportSpecifierKind::Named)
        .map(|specifier| {
            specifier
                .imported
                .clone()
                .unwrap_or_else(|| specifier.local.clone())
        })
        .collect()
}

impl ChunkArtifact {
    pub fn entry_path(&self) -> Option<&str> {
        select_entry_file(
            &self.js.entry_file,
            &self.analysis.entry_file,
            self.js
                .files
                .iter()
                .map(|file| (file.path.as_str(), file.metadata.role)),
        )
    }
}

/// Prefer a present recorded entry, then the analyzed entry, then the first
/// entry/runtime file, finally the first file. Never index a dangling entry.
fn select_entry_file<'a>(
    recorded: &str,
    analyzed: &str,
    files: impl IntoIterator<Item = (&'a str, FileRole)>,
) -> Option<&'a str> {
    files
        .into_iter()
        .min_by_key(|(path, role)| {
            if !recorded.is_empty() && *path == recorded {
                0
            } else if *path == analyzed {
                1
            } else if matches!(role, FileRole::Entry | FileRole::Runtime) {
                2
            } else {
                3
            }
        })
        .map(|(path, _)| path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn entry_selection_uses_present_files_and_stable_fallback_order() {
        let files = [
            ("first.js", FileRole::Runtime),
            ("analysis.js", FileRole::Entry),
            ("recorded.js", FileRole::Entry),
        ];
        assert_eq!(
            select_entry_file("recorded.js", "analysis.js", files),
            Some("recorded.js")
        );
        for recorded in ["", "missing.js"] {
            assert_eq!(
                select_entry_file(recorded, "analysis.js", files),
                Some("analysis.js")
            );
            assert_eq!(
                select_entry_file(recorded, "missing.js", files),
                Some("first.js")
            );
        }
        let modules = [("module.js", FileRole::Module)];
        assert_eq!(select_entry_file("", "", modules), Some("module.js"));
        assert_eq!(
            select_entry_file("", "", [modules[0], files[0]]),
            Some("first.js")
        );
        assert_eq!(select_entry_file("missing", "missing", []), None);
    }

    #[test]
    fn body_only_update_rejects_indexed_layout_changes() {
        let empty = || ChunkBundle {
            chunks: Vec::new(),
            chunk_table: ChunkTable::default(),
        };
        let (files, ()) = EmissionFiles::new(empty())
            .unwrap()
            .rewrite_bodies(|_, _| Ok(()))
            .unwrap();
        assert!(files.files().chunks.is_empty());

        let err = EmissionFiles::new(empty())
            .unwrap()
            .rewrite_bodies(|artifact, _| {
                artifact.chunk_table.intern("unexpected".to_string());
                Ok(())
            });
        assert!(err.is_err());
    }
}

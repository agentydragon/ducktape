//! A loaded JavaScript chunk and its files: source text, parsed ASTs and the
//! metadata emission carries for each file.

use source_identity::ChunkTable;
use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result};
use serde::Serialize;
use swc_common::{BytePos, SourceFile, sync::Lrc};

use js_ast::ParsedJsModule;
use paths::{chunk_id_for_js_path, parse_js_list};

pub const CANONICAL_CHUNK_ENTRY_FILE: &str = "entry.js";

pub struct LoadedJsChunks {
    pub chunks: Vec<JsChunk>,
    pub chunk_table: ChunkTable,
}

#[derive(Clone)]
pub struct JsChunk {
    pub entry_file: String,
    pub files: Vec<JsFile>,
    pub metadata: ChunkMetadata,
}

impl JsChunk {
    pub fn get_file(&self, path: &str) -> Option<&JsFile> {
        self.files.iter().find(|f| f.path == path)
    }

    pub fn remove_file(&mut self, path: &str) -> Option<JsFile> {
        let pos = self.files.iter().position(|f| f.path == path)?;
        Some(self.files.swap_remove(pos))
    }
}

#[derive(Clone)]
pub struct JsFile {
    pub path: String,
    pub body: JsFileBody,
    pub header_lines: Vec<String>,
    /// Per-binding leading comments to emit above each top-level
    /// statement that declares one of these binding names. Populated
    /// by the lowerer from `spec::member_selectors::Member::comment`; empty for files
    /// the spec doesn't annotate. Keys that don't match any
    /// top-level statement in the body are silently dropped at emit
    /// time. See `emit_js_module_with_comments`.
    pub binding_comments: BTreeMap<String, String>,
    /// Leading comments to emit above a specific top-level item by
    /// that item's source span low byte position. Populated by the
    /// lowerer from `anonymous_statements[].comment` after resolving
    /// the anonymous selector to the matched source statement.
    pub leading_item_comments: BTreeMap<BytePos, String>,
    pub metadata: FileMetadata,
}

#[derive(Clone)]
pub enum JsFileBody {
    Source(String),
    /// Original source representation with its read-only preparation AST.
    /// Mutable access promotes this to `Ast` before the body can change.
    SourceWithAst(SourceWithAst),
    Ast(ParsedJsModule),
}

/// Original bytes paired with a preparation AST. Fields stay private so
/// callers obtain mutable syntax only through `JsFile`'s invalidating methods.
#[derive(Clone)]
pub struct SourceWithAst {
    parsed: ParsedJsModule,
    source: Lrc<SourceFile>,
}

impl JsFile {
    pub fn source(&self) -> Option<&str> {
        match &self.body {
            JsFileBody::Source(source) => Some(source),
            JsFileBody::SourceWithAst(SourceWithAst { source, .. }) => Some(source.src.as_ref()),
            JsFileBody::Ast(_) => None,
        }
    }

    pub fn into_source(self) -> Option<String> {
        match self.body {
            JsFileBody::Source(source) => Some(source),
            JsFileBody::SourceWithAst(SourceWithAst { source, .. }) => Some(source.src.to_string()),
            JsFileBody::Ast(_) => None,
        }
    }

    pub fn ast(&self) -> Option<&ParsedJsModule> {
        match &self.body {
            JsFileBody::Source(_) => None,
            JsFileBody::Ast(ast) | JsFileBody::SourceWithAst(SourceWithAst { parsed: ast, .. }) => {
                Some(ast)
            }
        }
    }
}

#[derive(Debug, Clone)]
pub struct ChunkMetadata {
    pub source_path: String,
}

#[derive(Debug, Clone)]
pub struct FileMetadata {
    pub chunk_id: String,
    pub chunk_file: String,
    pub role: FileRole,
    pub source_path: String,
}

#[derive(Debug, Clone, Copy, Eq, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum FileRole {
    Entry,
    Module,
    Runtime,
}

pub fn load_js_chunks(input_root: &Path, js_list_path: &Path) -> Result<LoadedJsChunks> {
    let js_files = parse_js_list(&graph_provenance::read_to_string(js_list_path)?)?;
    let mut chunk_table = ChunkTable::default();
    let mut chunks = Vec::new();
    for entry in &js_files {
        let absolute_path = input_root.join(&entry.path);
        let entry_file = Path::new(&entry.path)
            .file_name()
            .and_then(|value| value.to_str())
            .context("source path missing file name")?
            .to_string();
        let chunk_name = chunk_id_for_js_path(&entry.path)?;
        chunk_table.intern(chunk_name.clone());
        let content = graph_provenance::read_to_string(&absolute_path)?;
        let files = vec![JsFile {
            path: entry_file.clone(),
            body: JsFileBody::Source(content),
            header_lines: Vec::new(),
            binding_comments: BTreeMap::new(),
            leading_item_comments: BTreeMap::new(),
            metadata: FileMetadata {
                chunk_id: chunk_name,
                chunk_file: entry_file.clone(),
                role: FileRole::Entry,
                source_path: entry.source_path.clone(),
            },
        }];
        chunks.push(JsChunk {
            entry_file,
            files,
            metadata: ChunkMetadata {
                source_path: entry.source_path.clone(),
            },
        });
    }
    Ok(LoadedJsChunks {
        chunks,
        chunk_table,
    })
}

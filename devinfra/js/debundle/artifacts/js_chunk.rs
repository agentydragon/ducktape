//! A loaded JavaScript chunk and its files: source text, parsed ASTs and the
//! metadata emission carries for each file.

use source_identity::ChunkTable;
use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result};
use serde::Serialize;
use swc_common::{BytePos, SourceFile, sync::Lrc};

use js_ast::{ParsedJsModule, emit_js_module_with_comments};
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

    pub fn insert_file(&mut self, file: JsFile) {
        if let Some(pos) = self.files.iter().position(|f| f.path == file.path) {
            self.files[pos] = file;
        } else {
            self.files.push(file);
        }
    }

    pub fn ordered_files(&self) -> Vec<&JsFile> {
        let mut files: Vec<_> = self.files.iter().collect();
        files.sort_by_key(|file| (file.path != self.entry_file, file.path.as_str()));
        files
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

pub struct JsFileAstParts {
    pub path: String,
    pub header_lines: Vec<String>,
    pub binding_comments: BTreeMap<String, String>,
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

    pub fn ast_mut(&mut self) -> Option<&mut ParsedJsModule> {
        // Original source is authoritative only while the retained AST is
        // read-only. Invalidate that representation before handing out a mut.
        if matches!(self.body, JsFileBody::SourceWithAst(_)) {
            let JsFileBody::SourceWithAst(SourceWithAst { parsed, .. }) =
                std::mem::replace(&mut self.body, JsFileBody::Source(String::new()))
            else {
                unreachable!("source AST variant was checked")
            };
            self.body = JsFileBody::Ast(parsed);
        }
        match &mut self.body {
            JsFileBody::Source(_) => None,
            JsFileBody::Ast(ast) | JsFileBody::SourceWithAst(SourceWithAst { parsed: ast, .. }) => {
                Some(ast)
            }
        }
    }

    pub fn into_ast_parts(self) -> Option<(JsFileAstParts, ParsedJsModule)> {
        match self.body {
            JsFileBody::Ast(ast) | JsFileBody::SourceWithAst(SourceWithAst { parsed: ast, .. }) => {
                Some((
                    JsFileAstParts {
                        path: self.path,
                        header_lines: self.header_lines,
                        binding_comments: self.binding_comments,
                        leading_item_comments: self.leading_item_comments,
                        metadata: self.metadata,
                    },
                    ast,
                ))
            }
            JsFileBody::Source(_) => None,
        }
    }

    pub fn from_ast_parts(parts: JsFileAstParts, ast: ParsedJsModule) -> Self {
        Self {
            path: parts.path,
            body: JsFileBody::Ast(ast),
            header_lines: parts.header_lines,
            binding_comments: parts.binding_comments,
            leading_item_comments: parts.leading_item_comments,
            metadata: parts.metadata,
        }
    }

    /// Preserve the original source representation while retaining a freshly
    /// prepared AST for read-only analysis. Call only before AST mutation.
    pub fn into_source_with_ast(self) -> Option<Self> {
        let JsFileBody::Ast(parsed) = self.body else {
            return None;
        };
        let source = parsed.source_file();
        Some(Self {
            body: JsFileBody::SourceWithAst(SourceWithAst { parsed, source }),
            ..self
        })
    }

    /// End read-only source analysis without enrolling pass-through files in
    /// emission rewrites that operate on ordinary retained ASTs.
    pub fn release_analysis_ast(&mut self) {
        if let JsFileBody::SourceWithAst(SourceWithAst { source, .. }) = &self.body {
            self.body = JsFileBody::Source(source.src.to_string());
        }
    }

    /// Consume self, replacing an AST body with its rendered source text.
    /// Returns None if the body was already source text.
    pub fn into_rendered_source(self) -> Option<Self> {
        let parsed = match self.body {
            JsFileBody::Ast(parsed) | JsFileBody::SourceWithAst(SourceWithAst { parsed, .. }) => {
                parsed
            }
            JsFileBody::Source(_) => return None,
        };
        Some(Self {
            body: JsFileBody::Source(parsed.source_text()),
            path: self.path,
            header_lines: self.header_lines,
            binding_comments: self.binding_comments,
            leading_item_comments: self.leading_item_comments,
            metadata: self.metadata,
        })
    }

    /// Render the current body without changing its source or identity.
    pub fn render_source(&self) -> Result<String> {
        match &self.body {
            JsFileBody::Source(source) => Ok(source.clone()),
            JsFileBody::SourceWithAst(SourceWithAst { source, .. }) => Ok(source.src.to_string()),
            JsFileBody::Ast(ast) => emit_js_module_with_comments(
                ast,
                &self.header_lines,
                &self.binding_comments,
                &self.leading_item_comments,
            ),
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
    let js_files = parse_js_list(&graph_provenance::read_source_to_string(js_list_path)?)?;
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
        let content = graph_provenance::read_source_to_string(&absolute_path)?;
        graph_provenance::record_chunk_source(
            &chunk_name,
            &entry.source_path,
            &absolute_path,
            content.as_bytes(),
        )?;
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

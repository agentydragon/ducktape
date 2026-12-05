//! Spec selectors to canonical source ownership: each chunk's source-AST
//! facts, the joint selector solve, and the member and anonymous-statement
//! claims it settles. Elaboration and lowering build on this; it has no
//! dependency on the Rust analysis pipeline.

pub mod chunk_ast;
mod chunk_preparation;
mod member_claims;
mod resolved_ownership;
pub mod source_ast;

use anyhow::Result;
use artifact::{ChunkBundle, JsFile, chunk_runtime_entry};
use js_ast::ParsedJsModule;
use source_identity::{ChunkId, StatementId};
use std::collections::{BTreeMap, BTreeSet};

pub use chunk_preparation::{PreparedChunk, eligible_member_indices, solve_selectors};
pub use member_claims::{MemberClaimInput, project_member_claims};
pub use resolved_ownership::{
    CanonicalOwnership, ClaimSelector, OwnershipClaim, UnitReferences, resolve_ownership,
};

/// One chunk's runtime entry: all the source the selector front end reads.
pub struct FrontendChunkInput<'a> {
    pub chunk_id: &'a str,
    pub chunk_id_interned: ChunkId,
    pub runtime_file: &'a JsFile,
    pub runtime_ast: &'a ParsedJsModule,
}

impl<'a> FrontendChunkInput<'a> {
    /// `chunk_id`'s runtime entry in a prepared bundle; `file` overrides the entry.
    pub fn from_bundle(
        artifact: &'a ChunkBundle,
        chunk_id: &'a str,
        file: Option<&str>,
    ) -> Result<Self> {
        let (chunk_id_interned, runtime_file, runtime_ast) =
            chunk_runtime_entry(artifact, chunk_id, file)?;
        Ok(Self {
            chunk_id,
            chunk_id_interned,
            runtime_file,
            runtime_ast,
        })
    }
}

/// Canonical binding ownership after the joint selector solve. Lowering applies
/// these same decisions when it mutates output plans; analysis projection uses
/// them to resolve layout-relative member premises.
#[derive(Debug, Default)]
pub struct MemberClaimProjection {
    pub owned_bindings: BTreeSet<String>,
    pub claimed_members: BTreeMap<(usize, usize), String>,
    pub claimed_anonymous_statements: BTreeMap<(usize, usize), StatementId>,
}

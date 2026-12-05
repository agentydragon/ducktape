//! Spec selectors to canonical source ownership: each chunk's source-AST
//! facts, the joint selector solve, and the member and anonymous-statement
//! claims it settles. Elaboration and lowering build on this; it has no
//! dependency on the Rust analysis pipeline.

pub mod chunk_ast;
mod chunk_preparation;
mod member_claims;
mod resolved_ownership;
pub mod source_ast;

use js_ast::ParsedJsModule;
use js_chunk::JsFile;
use source_identity::{ChunkId, StatementId};
use std::collections::{BTreeMap, BTreeSet};

pub use chunk_preparation::{
    PreparedChunk, chunk_unassigned_mode, eligible_member_indices, solve_selectors,
};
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

/// Canonical binding ownership after the joint selector solve. Lowering applies
/// these same decisions when it mutates output plans; analysis projection uses
/// them to resolve layout-relative member premises.
#[derive(Debug, Default)]
pub struct MemberClaimProjection {
    pub owned_bindings: BTreeSet<String>,
    pub claimed_members: BTreeMap<(usize, usize), String>,
    pub claimed_anonymous_statements: BTreeMap<(usize, usize), StatementId>,
}

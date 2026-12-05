//! Source-layout facts from one pass over a chunk's top-level syntax: where
//! each post-split source unit sits, and which statements group bindings.

use serde::Serialize;
use source_identity::{SourceUnitOrdinal, StatementId};
use swc_ecma_ast::Id;

/// One post-split source unit's location in the retained raw module body.
#[derive(Debug, Clone, Copy, Eq, PartialEq)]
pub struct SourceUnitSyntaxLocation {
    pub ordinal: SourceUnitOrdinal,
    pub statement: StatementId,
    /// Present for each top-level variable declarator, including singleton
    /// declarations. Non-variable statements have no declarator offset.
    pub declarator_offset: Option<usize>,
}

/// Exact identity of one destructuring declarator retained by the existing
/// source-AST pass. Names are deliberately absent: SWC `Id` carries hygiene.
#[derive(Debug, Clone, Eq, PartialEq, Serialize)]
pub struct DestructuringDeclaratorGroup {
    pub ordinal: SourceUnitOrdinal,
    pub statement: StatementId,
    pub declarator_offset: usize,
    pub bindings: Vec<Id>,
}

/// A top-level control-flow body that owns one or more hoisted `var` bindings.
#[derive(Debug, Clone, Eq, PartialEq, Serialize)]
pub struct NestedVarStatement {
    pub statement: StatementId,
    pub bindings: Vec<Id>,
}

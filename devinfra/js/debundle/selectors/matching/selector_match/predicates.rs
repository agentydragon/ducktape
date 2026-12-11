//! `STR_LITERAL_MATCHING_RE`, `AST_CONTAINS_STRING` and `AST_CONTAINS_BINDING`
//! predicate recognition.

use chunk_facts::{NodeId, NodeKind};
use source_match_holes::{
    AST_CONTAINS_BINDING_PREDICATE, AST_CONTAINS_STRING_PREDICATE, STRING_LITERAL_REGEX_PREDICATE,
};

use crate::index::Index;

/// The regex pattern of a well-formed `STR_LITERAL_MATCHING_RE("re")` predicate
/// at `node`: a `Call` of exactly the predicate callee with one string-literal
/// argument. Mirrors `holes.rs::string_literal_regex_pattern`. The predicate
/// matches a string-literal subject whose value matches `re`, not by structure.
pub(crate) fn regex_predicate_pattern(index: &Index, node: NodeId) -> Option<&str> {
    if index.kind_of(node) != NodeKind::Call {
        return None;
    }
    let kids = index.children_of(node);
    let [callee, arg] = kids else {
        return None;
    };
    let is_predicate = index
        .ident_of(*callee)
        .is_some_and(|name| name == STRING_LITERAL_REGEX_PREDICATE);
    (is_predicate && index.kind_of(*arg) == NodeKind::StrLit)
        .then(|| index.str_lit_of(*arg))
        .flatten()
}

/// Exact string literal required anywhere below the candidate expression.
/// Unlike regex matching, this has an invariant token, so the existing token
/// posting index filters candidates before the subtree walk.
pub(crate) fn descendant_string_pattern(index: &Index, node: NodeId) -> Option<&str> {
    if index.kind_of(node) != NodeKind::Call {
        return None;
    }
    let [callee, arg] = index.children_of(node) else {
        return None;
    };
    (index.ident_of(*callee) == Some(AST_CONTAINS_STRING_PREDICATE)
        && index.kind_of(*arg) == NodeKind::StrLit)
        .then(|| index.str_lit_of(*arg))
        .flatten()
}

pub(crate) fn subtree_contains_string(index: &Index, root: NodeId, expected: &str) -> bool {
    let mut pending = vec![root];
    while let Some(node) = pending.pop() {
        if index.str_lit_of(node) == Some(expected) {
            return true;
        }
        pending.extend_from_slice(index.children_of(node));
    }
    false
}

/// An `AST_CONTAINS_BINDING` call at `node`: the anchor identifier node and,
/// once the resolver has appended it, the anchor's chunk binding. `None` when
/// `node` is not a call of that callee with an identifier first argument.
pub(crate) struct ContainsBinding<'a> {
    pub(crate) anchor_node: NodeId,
    pub(crate) anchor: &'a str,
    /// `None` for the authored one-argument form, which the matcher rejects.
    pub(crate) binding: Option<&'a str>,
    /// The appended binding literal, absorbed like a predicate argument.
    pub(crate) binding_node: Option<NodeId>,
}

pub(crate) fn contains_binding_call(index: &Index, node: NodeId) -> Option<ContainsBinding<'_>> {
    if index.kind_of(node) != NodeKind::Call {
        return None;
    }
    let (callee, args) = index.children_of(node).split_first()?;
    if index.ident_of(*callee) != Some(AST_CONTAINS_BINDING_PREDICATE) {
        return None;
    }
    let (anchor_node, binding_node) = match args {
        [anchor] => (*anchor, None),
        [anchor, binding] if index.kind_of(*binding) == NodeKind::StrLit => {
            (*anchor, Some(*binding))
        }
        _ => return None,
    };
    if index.kind_of(anchor_node) != NodeKind::Ident {
        return None;
    }
    Some(ContainsBinding {
        anchor_node,
        anchor: index.ident_of(anchor_node)?,
        binding: binding_node.and_then(|binding| index.str_lit_of(binding)),
        binding_node,
    })
}

/// `AST_CONTAINS_BINDING(...)` written as a statement: an expression
/// statement whose sole child is the call.
pub(crate) fn contains_binding_statement(
    index: &Index,
    node: NodeId,
) -> Option<ContainsBinding<'_>> {
    if index.kind_of(node) != NodeKind::ExprStmt {
        return None;
    }
    let [call] = index.children_of(node) else {
        return None;
    };
    contains_binding_call(index, *call)
}

/// The expression or statement form of `AST_CONTAINS_BINDING` at `node`.
pub(crate) fn contains_binding_predicate(
    index: &Index,
    node: NodeId,
) -> Option<ContainsBinding<'_>> {
    contains_binding_call(index, node).or_else(|| contains_binding_statement(index, node))
}

/// Whether the subtree at `root` reads or writes an identifier spelled
/// `name`. Declarations are not references: binding patterns and function or
/// class names are skipped. Identity is the spelling, as for
/// a template's free identifiers.
pub(crate) fn subtree_references(index: &Index, root: NodeId, name: &str) -> bool {
    let mut pending = vec![root];
    while let Some(node) = pending.pop() {
        let kind = index.kind_of(node);
        if matches!(kind, NodeKind::Ident | NodeKind::Shorthand)
            && index.ident_of(node) == Some(name)
        {
            return true;
        }
        let children = index.children_of(node);
        // A declaration's or named expression's own name is child 0
        // (mirrors `source_match::free_identifiers`).
        let named = match kind {
            NodeKind::FnDecl | NodeKind::ClassDecl => !children.is_empty(),
            NodeKind::FnExpr | NodeKind::ClassExpr => children.len() == 2,
            _ => false,
        };
        pending.extend_from_slice(if named { &children[1..] } else { children });
        if let Some(super_class) = index.super_class_of(node) {
            pending.push(super_class);
        }
    }
    false
}

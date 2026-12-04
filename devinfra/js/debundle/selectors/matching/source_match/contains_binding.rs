//! `AST_CONTAINS_BINDING(Anchor)`: the authored form names a spec entity; the
//! resolver appends the entity's settled chunk binding as a string argument
//! before matching, the only form `selector_match` accepts.

use super::*;
use source_match_holes::AST_CONTAINS_BINDING_PREDICATE;
use swc_ecma_visit::{VisitMut, VisitMutWith};

/// The anchor of an authored `AST_CONTAINS_BINDING(Anchor)` call, or `None`
/// when `call` is not one. `Err` when the callee is right but the arguments
/// are not exactly one identifier.
fn authored_anchor(call: &CallExpr) -> Option<Result<&Ident, ()>> {
    let Callee::Expr(callee) = &call.callee else {
        return None;
    };
    let Expr::Ident(callee) = callee.as_ref() else {
        return None;
    };
    if callee.sym.as_ref() != AST_CONTAINS_BINDING_PREDICATE {
        return None;
    }
    Some(match call.args.as_slice() {
        [ExprOrSpread { spread: None, expr }] => match expr.as_ref() {
            Expr::Ident(anchor) => Ok(anchor),
            _ => Err(()),
        },
        _ => Err(()),
    })
}

#[derive(Default)]
struct AnchorCollector {
    anchors: BTreeSet<String>,
    malformed: bool,
}

impl Visit for AnchorCollector {
    fn visit_call_expr(&mut self, call: &CallExpr) {
        match authored_anchor(call) {
            Some(Ok(anchor)) => {
                self.anchors.insert(anchor.sym.to_string());
            }
            Some(Err(())) => self.malformed = true,
            None => call.visit_children_with(self),
        }
    }
}

/// Rejects an authored `AST_CONTAINS_BINDING` whose arguments are not one
/// identifier, including a hand-written binding argument.
pub(crate) fn validate_contains_binding(items: &[ModuleItem]) -> MatchResult<()> {
    let mut collector = AnchorCollector::default();
    items.visit_with(&mut collector);
    if collector.malformed {
        return Err(unsupported_error(selector_match::Unsupported {
            reason: "AST_CONTAINS_BINDING takes exactly one identifier naming a spec entity",
        }));
    }
    Ok(())
}

struct AnchorBinder<'a> {
    bindings: &'a BTreeMap<String, String>,
}

impl VisitMut for AnchorBinder<'_> {
    fn visit_mut_call_expr(&mut self, call: &mut CallExpr) {
        let binding = match authored_anchor(call) {
            Some(Ok(anchor)) => self.bindings.get(anchor.sym.as_ref()),
            _ => None,
        };
        match binding {
            Some(binding) => call.args.push(ExprOrSpread {
                spread: None,
                expr: Box::new(Expr::Lit(Lit::Str(js_ast::synthesized_str(
                    binding.as_str(),
                )))),
            }),
            None => call.visit_mut_children_with(self),
        }
    }
}

/// The entities the `AST_CONTAINS_BINDING` calls in `items` name.
pub(crate) fn contains_binding_anchors(items: &[ModuleItem]) -> BTreeSet<String> {
    let mut collector = AnchorCollector::default();
    items.visit_with(&mut collector);
    collector.anchors
}

/// Resolves each `AST_CONTAINS_BINDING(Anchor)` in `module` to
/// `bindings[Anchor]`.
pub(crate) fn bind_anchors(module: &mut Module, bindings: &BTreeMap<String, String>) {
    module.visit_mut_with(&mut AnchorBinder { bindings });
}

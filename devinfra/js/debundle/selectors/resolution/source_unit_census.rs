//! Per-source-unit declarations for selector resolution, plus optional
//! binding references for placement views.

use std::collections::BTreeSet;

use binding_targets::{
    TargetAccessRecorder, record_assign_target, record_pat_write, record_update_target,
};
use js_ast::{StatementKind, classify_item};
use js_ast::{collect_declared_names, top_level_item_views};
use lazy_boundary::{
    LazyBoundary, LazyPosition, impl_lazy_callable_visits, impl_lazy_class_visits,
};
use source_identity::SourceUnitOrdinal;
use swc_ecma_ast::*;
use swc_ecma_visit::{Visit, VisitWith};

pub struct SourceUnit {
    pub ordinal: SourceUnitOrdinal,
    pub kind: StatementKind,
    pub declared: BTreeSet<Id>,
}

/// One entry per post-split source unit, in source order.
pub fn source_unit_census(body: &[ModuleItem]) -> Vec<SourceUnit> {
    top_level_item_views(body)
        .iter()
        .enumerate()
        .map(|(ordinal, view)| {
            let item = view.as_module_item();
            SourceUnit {
                ordinal: SourceUnitOrdinal(ordinal),
                kind: classify_item(item),
                declared: collect_declared_names(item),
            }
        })
        .collect()
}

/// Top-level bindings each source unit in `body` reads or rebinds anywhere,
/// including inside deferred code. `units` is the census for the same body.
pub fn collect_source_unit_references(
    body: &[ModuleItem],
    units: &[SourceUnit],
) -> Vec<BTreeSet<Id>> {
    let top_level = units
        .iter()
        .flat_map(|unit| unit.declared.iter().cloned())
        .collect::<BTreeSet<_>>();
    top_level_item_views(body)
        .iter()
        .map(|view| {
            let mut names = NamedBindings::default();
            view.as_module_item().visit_with(&mut names);
            names.ids.intersection(&top_level).cloned().collect()
        })
        .collect()
}

/// Every identifier a unit reads or rebinds. Walks exactly the syntax the
/// analysis statement-facts collector walks (the shared lazy-boundary
/// traversal), ignoring where in that syntax each name sits: the equivalence
/// test in `//devinfra/js/debundle/rust_pipeline:source_unit_census_equivalence_test`
/// holds the two to the same set.
#[derive(Default)]
struct NamedBindings {
    ids: BTreeSet<Id>,
    position: LazyPosition,
}

impl LazyBoundary for NamedBindings {
    fn position(&mut self) -> &mut LazyPosition {
        &mut self.position
    }
}

impl TargetAccessRecorder for NamedBindings {
    fn record_binding_write(&mut self, id: &Id) {
        self.ids.insert(id.clone());
    }
}

impl Visit for NamedBindings {
    fn visit_ident(&mut self, node: &Ident) {
        self.ids.insert(node.to_id());
    }

    fn visit_binding_ident(&mut self, _node: &BindingIdent) {}

    fn visit_import_decl(&mut self, _node: &ImportDecl) {}

    fn visit_export_all(&mut self, _node: &ExportAll) {}

    fn visit_named_export(&mut self, node: &NamedExport) {
        if node.src.is_some() {
            return;
        }
        for specifier in &node.specifiers {
            if let ExportSpecifier::Named(named) = specifier
                && let ModuleExportName::Ident(ident) = &named.orig
            {
                self.ids.insert(ident.to_id());
            }
        }
    }

    fn visit_assign_expr(&mut self, node: &AssignExpr) {
        record_assign_target(&node.left, self);
        node.visit_children_with(self);
    }

    fn visit_update_expr(&mut self, node: &UpdateExpr) {
        record_update_target(&node.arg, self);
        node.visit_children_with(self);
    }

    fn visit_for_head(&mut self, head: &ForHead) {
        match head {
            ForHead::Pat(pattern) => record_pat_write(pattern, self),
            ForHead::VarDecl(declaration) => {
                for declarator in &declaration.decls {
                    record_pat_write(&declarator.name, self);
                }
            }
            ForHead::UsingDecl(_) => {}
        }
        head.visit_children_with(self);
    }

    fn visit_call_expr(&mut self, node: &CallExpr) {
        if let Callee::Expr(callee) = &node.callee {
            callee.visit_with(self);
        }
        node.args.visit_with(self);
    }

    fn visit_new_expr(&mut self, node: &NewExpr) {
        node.callee.visit_with(self);
        node.args.visit_with(self);
    }

    fn visit_opt_call(&mut self, node: &OptCall) {
        node.callee.visit_with(self);
        node.args.visit_with(self);
    }

    fn visit_tagged_tpl(&mut self, node: &TaggedTpl) {
        node.tag.visit_with(self);
        node.tpl.visit_with(self);
    }

    // A declaration's own name is not a use of it.
    fn visit_fn_decl(&mut self, node: &FnDecl) {
        node.function.visit_with(self);
    }
    fn visit_fn_expr(&mut self, node: &FnExpr) {
        node.function.visit_with(self);
    }
    fn visit_class_decl(&mut self, node: &ClassDecl) {
        node.class.visit_with(self);
    }
    fn visit_class_expr(&mut self, node: &ClassExpr) {
        node.class.visit_with(self);
    }

    impl_lazy_callable_visits!();
    impl_lazy_class_visits!();
}

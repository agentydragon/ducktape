//! The selector resolver's own per-source-unit census: what each unit is,
//! what it declares and which of the chunk's top-level bindings it names.
//!
//! TODO(option C, <devinfra/js/debundle/TODO.md> § Selector reference census):
//! retire the reference census once `cross_ref` and `intrinsic_alias` are gone.

use std::collections::{BTreeMap, BTreeSet};

use analysis_domain::item_views::{collect_declared_names, top_level_item_views};
use analysis_domain::lazy_boundary::{LazyBoundary, LazyPosition};
use analysis_domain::{impl_lazy_callable_visits, impl_lazy_class_visits};
use binding_targets::{
    TargetAccessRecorder, record_assign_target, record_pat_write, record_update_target,
};
use js_ast::{StatementKind, classify_item};
use source_identity::SourceUnitOrdinal;
use swc_ecma_ast::*;
use swc_ecma_visit::{Visit, VisitWith};

pub struct SourceUnit {
    pub ordinal: SourceUnitOrdinal,
    pub kind: StatementKind,
    pub declared: BTreeSet<Id>,
    /// Top-level bindings of this chunk that the unit reads or rebinds
    /// anywhere, eagerly or inside deferred code. Includes its own.
    pub referenced: BTreeSet<Id>,
}

/// One entry per post-split source unit, in source order.
pub fn source_unit_census(body: &[ModuleItem]) -> Vec<SourceUnit> {
    let views = top_level_item_views(body);
    let mut units = views
        .iter()
        .enumerate()
        .map(|(ordinal, view)| {
            let item = view.as_module_item();
            let mut names = NamedBindings::default();
            item.visit_with(&mut names);
            (
                SourceUnit {
                    ordinal: SourceUnitOrdinal(ordinal),
                    kind: classify_item(item),
                    declared: collect_declared_names(item),
                    referenced: BTreeSet::new(),
                },
                names.ids,
            )
        })
        .collect::<Vec<_>>();
    let top_level = units
        .iter()
        .flat_map(|(unit, _)| unit.declared.iter().cloned())
        .collect::<BTreeSet<_>>();
    for (unit, names) in &mut units {
        unit.referenced = names.intersection(&top_level).cloned().collect();
    }
    units.into_iter().map(|(unit, _)| unit).collect()
}

/// Every identifier a unit reads or rebinds. Walks exactly the syntax the
/// analysis statement-facts collector walks (the shared lazy-boundary
/// traversal), ignoring where in that syntax each name sits: the equivalence
/// test in `//devinfra/js/debundle:source_unit_census_equivalence_test`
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

/// The first unit, in source order, declaring each top-level binding. A
/// repeated `var` is one binding with several declaration sites.
pub fn first_declaring_units(census: &[SourceUnit]) -> BTreeMap<&Id, SourceUnitOrdinal> {
    let mut first = BTreeMap::new();
    for unit in census {
        for binding in &unit.declared {
            first.entry(binding).or_insert(unit.ordinal);
        }
    }
    first
}

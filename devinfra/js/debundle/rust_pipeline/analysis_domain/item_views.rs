use super::*;
use crate::builtins;
use inference::{FactContext, IterativeInference, IterativeRules};
use js_ast::{TopLevelItemView, collect_declared_names, item_var_decl};

/// Walk `body` and collect the subset of `builtins::GLOBALS` (every
/// global a builtin row or data property names — receivers like
/// `Math`/`Object`, callables like `Boolean`/`Symbol`, constructors
/// like `Map`/`Set`) that are
/// declared at the chunk's top-level scope (`var/let/const`,
/// `function`, `class`, exported decls) or bound by an import
/// specifier (default / namespace / named). The classifier consults
/// this set to skip the builtin table for any name the chunk shadows —
/// `const Math = …` and `import { Math } from "./userland"` both
/// make `Math.PI` an Unknown read, and `const Map = class { … }`
/// makes `new Map()` an Unknown construction, not the built-in.
/// See rust_pipeline/docs/design.md A8.
pub fn compute_shadowed_globals(body: &[TopLevelItemView<'_>]) -> BTreeSet<&'static str> {
    let mut shadowed = BTreeSet::new();
    let try_shadow = |name: &str, into: &mut BTreeSet<&'static str>| {
        if let Some(global) = builtins::GLOBALS.get(name) {
            into.insert(*global);
        }
    };
    for item in body {
        let item = item.as_module_item();
        for id in collect_declared_names(item) {
            try_shadow(id.0.as_ref(), &mut shadowed);
        }
        if let ModuleItem::ModuleDecl(ModuleDecl::Import(import)) = item {
            for spec in &import.specifiers {
                try_shadow(spec.local().sym.as_ref(), &mut shadowed);
            }
        }
    }
    shadowed
}

/// `(name, init, kind)` for every chunk-top `const`/`let`/`var` declarator
/// binding one identifier to a non-function initializer. Comma-list
/// declarations are pre-split by `top_level_item_views`.
pub fn top_level_initializers(item: &ModuleItem) -> Vec<(String, &Expr, VarDeclKind)> {
    let Some(var) = item_var_decl(item) else {
        return Vec::new();
    };
    var.decls
        .iter()
        .filter_map(|decl| {
            let Pat::Ident(binding) = &decl.name else {
                return None;
            };
            let init = decl.init.as_deref()?;
            (!matches!(init, Expr::Fn(_) | Expr::Arrow(_)))
                .then(|| (binding.id.sym.to_string(), init, var.kind))
        })
        .collect()
}

/// The positive closure of a value class over chunk-top `const` aliases:
/// `(target, None)` holds the class outright, `(target, Some(source))` when
/// `source` does. A closure rather than one source pass, so an alias of a
/// later declaration still closes.
pub fn close_const_aliases(
    seed: &BTreeSet<String>,
    aliases: impl IntoIterator<Item = (String, Option<String>)>,
) -> BTreeSet<String> {
    let mut inference = IterativeInference::new(ConstAliasRules);
    for name in seed {
        inference.seed(name.clone(), ());
    }
    inference.solve_values(aliases).into_keys().collect()
}

struct ConstAliasRules;

impl IterativeRules for ConstAliasRules {
    type Key = String;
    type Fact = ();
    type Rule = (String, Option<String>);

    type MergeScratch = ();
    fn evaluate(&self, (target, source): &Self::Rule, context: &mut impl FactContext<String, ()>) {
        if source
            .as_ref()
            .is_none_or(|source| context.read(source.clone()).is_some())
        {
            context.propose(target.clone(), ());
        }
    }

    fn merge(_: &String, _: &mut (), _: ()) -> bool {
        false
    }
}

pub fn class_of_item(item: &ModuleItem) -> Option<&Class> {
    match item {
        ModuleItem::Stmt(Stmt::Decl(Decl::Class(cls))) => Some(&cls.class),
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(decl)) => match &decl.decl {
            Decl::Class(cls) => Some(&cls.class),
            _ => None,
        },
        ModuleItem::ModuleDecl(ModuleDecl::ExportDefaultDecl(decl)) => match &decl.decl {
            DefaultDecl::Class(cls) => Some(&cls.class),
            _ => None,
        },
        _ => None,
    }
}

/// `true` when the statement's declared binding is directly a
/// function value. See [`StatementFacts::declares_direct_function`].
pub fn declares_direct_function(item: &ModuleItem) -> bool {
    match item {
        ModuleItem::Stmt(Stmt::Decl(Decl::Fn(_))) => true,
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(decl))
            if matches!(decl.decl, Decl::Fn(_)) =>
        {
            true
        }
        ModuleItem::ModuleDecl(ModuleDecl::ExportDefaultDecl(decl))
            if matches!(decl.decl, DefaultDecl::Fn(_)) =>
        {
            true
        }
        _ => item_var_decl(item).is_some_and(|var| {
            var.decls.len() == 1
                && matches!(&var.decls[0].name, Pat::Ident(_))
                && var.decls[0]
                    .init
                    .as_deref()
                    .map(Expr::unwrap_parens)
                    .is_some_and(|init| matches!(init, Expr::Fn(_) | Expr::Arrow(_)))
        }),
    }
}

pub fn collect_async_direct_function_bindings(body: &[TopLevelItemView<'_>]) -> BTreeSet<Id> {
    body.iter()
        .filter_map(|item| async_direct_function_binding(item.as_module_item()))
        .collect()
}

fn async_direct_function_binding(item: &ModuleItem) -> Option<Id> {
    match item {
        ModuleItem::Stmt(Stmt::Decl(Decl::Fn(fn_decl))) if fn_decl.function.is_async => {
            Some(fn_decl.ident.to_id())
        }
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(decl)) => match &decl.decl {
            Decl::Fn(fn_decl) if fn_decl.function.is_async => Some(fn_decl.ident.to_id()),
            _ => item_var_decl(item).and_then(async_var_function_binding),
        },
        ModuleItem::ModuleDecl(ModuleDecl::ExportDefaultDecl(decl)) => match &decl.decl {
            DefaultDecl::Fn(fn_expr) if fn_expr.function.is_async => {
                fn_expr.ident.as_ref().map(|ident| ident.to_id())
            }
            _ => None,
        },
        _ => item_var_decl(item).and_then(async_var_function_binding),
    }
}

fn async_var_function_binding(var: &VarDecl) -> Option<Id> {
    if var.decls.len() != 1 {
        return None;
    }
    let Pat::Ident(binding) = &var.decls[0].name else {
        return None;
    };
    let init = var.decls[0].init.as_deref().map(Expr::unwrap_parens)?;
    let is_async = match init {
        Expr::Fn(fn_expr) => fn_expr.function.is_async,
        Expr::Arrow(arrow) => arrow.is_async,
        _ => false,
    };
    is_async.then(|| binding.id.to_id())
}

use source_identity::{SourceUnitOrdinal, StatementId};
use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::path::Path;

use anyhow::{Context, Result};
use binding_targets::{
    DeclShape, decl_shape, declaration_ids, declaration_name_strings, hoisted_var_ids,
};
use serde::{Deserialize, Serialize};
use swc_atoms::{Atom, Wtf8Atom};
use swc_common::comments::{Comment, CommentKind, Comments, SingleThreadedComments};
use swc_common::sync::Lrc;
use swc_common::{
    BytePos, DUMMY_SP, EqIgnoreSpan, FileName, GLOBALS, Globals, Mark, SourceFile, SourceMap, Span,
    Spanned, SyntaxContext,
};
use swc_ecma_ast::{
    ArrayLit, CallExpr, Callee, ComputedPropName, Decl, DefaultDecl, EsReserved, ExportDecl,
    ExportNamedSpecifier, ExportSpecifier, Expr, ExprOrSpread, Id, Ident, IdentName, ImportDecl,
    ImportNamedSpecifier, ImportPhase, ImportSpecifier, Lit, MemberExpr, MemberProp, MetaPropExpr,
    MetaPropKind, Module, ModuleDecl, ModuleExportName, ModuleItem, NamedExport, NewExpr, Stmt,
    Str, VarDecl, VarDeclKind, VarDeclarator,
};
use swc_ecma_codegen::text_writer::JsWriter;
use swc_ecma_codegen::{Config, Emitter};
use swc_ecma_parser::{Parser, StringInput, Syntax, TsSyntax, lexer::Lexer};
use swc_ecma_transforms_base::resolver;
use swc_ecma_visit::{VisitMutWith, VisitWith};

/// Construct the hygiene-aware `Id` for a chunk-top-level binding.
/// SWC's `resolver` pass assigns `ctxt = SyntaxContext::empty().apply_mark(top_level_mark)`
/// to every top-level binding in a parsed `Module`. Spec-derived
/// String names (which carry no ctxt) are resolved to their `Id` by
/// pairing the sym with this canonical ctxt.
pub fn top_level_id(sym: &str, top_level_mark: Mark) -> Id {
    (
        Atom::from(sym),
        SyntaxContext::empty().apply_mark(top_level_mark),
    )
}

/// A literal whose evaluation produces a primitive JS value (in particular, not a RegExp).
/// Callers matching source syntax choose whether to unwrap parentheses first.
pub fn is_primitive_literal(expr: &Expr) -> bool {
    matches!(
        expr,
        Expr::Lit(Lit::Str(_) | Lit::Num(_) | Lit::Bool(_) | Lit::Null(_) | Lit::BigInt(_))
    )
}

/// Whether this syntax guarantees a primitive result on normal completion.
/// Coercion can still execute user code or throw. Short-circuiting operators
/// can return an operand of any type.
pub fn has_definite_primitive_result(expression: &Expr) -> bool {
    match expression.unwrap_parens() {
        Expr::Lit(Lit::Regex(_)) => false,
        Expr::Lit(_) | Expr::Tpl(_) | Expr::Unary(_) | Expr::Update(_) => true,
        Expr::Bin(binary) => !binary.op.may_short_circuit(),
        _ => false,
    }
}

/// No holes or spreads: every element is an explicit primitive literal.
pub fn is_dense_primitive_array(array: &ArrayLit) -> bool {
    array.elems.iter().all(|element| {
        element.as_ref().is_some_and(|element| {
            element.spread.is_none() && is_primitive_literal(element.expr.unwrap_parens())
        })
    })
}

/// Run `body` inside a fresh `swc_common::GLOBALS` arena. Production
/// entry point (`main.rs`) wraps the
/// whole program in `GLOBALS.set(...)`; tests that exercise the parse
/// pipeline directly (vs. through a subprocess) must wrap each test
/// body in this helper so `Mark::new()` inside `resolver` has an
/// arena to mint into.
///
/// Within a single thread, nested `GLOBALS.set` calls take the inner
/// scope's value for the duration of the inner closure — so this is
/// safe to call from a unit test even if the enclosing thread already
/// has its own GLOBALS set.
pub fn with_swc_globals<R>(body: impl FnOnce() -> R) -> R {
    let globals = Globals::default();
    GLOBALS.set(&globals, body)
}

/// Parsed module with SWC hygiene contexts assigned.
///
/// `unresolved_mark` / `top_level_mark` are the two `Mark`s the
/// `resolver` pass used when annotating every `Ident` in `module`
/// with its `SyntaxContext`. Downstream synthesis sites that mint new
/// bindings must derive fresh marks from `top_level_mark` (via
/// `Mark::fresh(top_level_mark)`) so the new bindings nest correctly
/// under the same chunk-root context.
///
/// See <devinfra/js/debundle/TODO.md> "Rename pipeline" for why
/// hygiene contexts matter to the debundler: they make
/// `ident.to_id() = (sym, ctxt)` the canonical binding identity,
/// distinguishing two same-named bindings declared in different
/// scopes.
#[derive(Clone)]
pub struct ParsedJsModule {
    pub cm: Lrc<SourceMap>,
    pub module: Module,
    pub unresolved_mark: Mark,
    pub top_level_mark: Mark,
}

/// Items the tool synthesized itself, carried in the parsed module's own source
/// map and hygiene marks: a synthesized name resolves in the same context as the
/// chunk's own bindings, which is what makes the emitted file loadable next to it.
pub fn synthesized_module(source: &ParsedJsModule, body: Vec<ModuleItem>) -> ParsedJsModule {
    ParsedJsModule {
        cm: source.cm.clone(),
        module: Module {
            span: DUMMY_SP,
            body,
            shebang: None,
        },
        unresolved_mark: source.unresolved_mark,
        top_level_mark: source.top_level_mark,
    }
}

/// Identifier reference sites that have no lexical binding in one parsed
/// module. This is an inventory only: an unresolved identifier may name a host
/// global and still needs a separate host/read proof before it carries value or
/// effect authority.
#[derive(Debug, Clone, Eq, PartialEq)]
pub struct ParsedGlobalUses {
    /// Unresolved binding identity to every reference span in the source AST.
    pub uses: BTreeMap<Id, Vec<Span>>,
    /// Whether source contains a construct whose dynamic scope can affect
    /// identifier resolution (`with` or nontrivial direct `eval`).
    pub dynamic_scope: bool,
}

/// Exact `ParsedGlobalUses` sites that a successful vendor strip removed from
/// the emitted residual of the same chunk.
#[derive(Debug, Clone, Default, Eq, PartialEq)]
pub struct GlobalUseElisions {
    pub uses: BTreeMap<Id, Vec<Span>>,
}

impl ParsedJsModule {
    pub fn line_index(&self) -> SourceLineIndex {
        SourceLineIndex::for_source_map(&self.cm)
    }

    /// The source file whose byte positions and text the parsed spans refer to.
    pub fn source_file(&self) -> Lrc<SourceFile> {
        self.cm.files()[0].clone()
    }

    /// Copy the source text retained by the parser.
    pub fn source_text(&self) -> String {
        self.source_file().src.to_string()
    }
}

#[derive(Clone, Debug)]
pub struct SourceLineIndex {
    files: Vec<Lrc<SourceFile>>,
}

impl SourceLineIndex {
    pub fn for_source_map(cm: &SourceMap) -> Self {
        Self {
            files: cm.files().to_vec(),
        }
    }

    pub fn line_for_span(&self, span: swc_common::Span) -> Option<usize> {
        if span.is_dummy() {
            return None;
        }
        self.line_for_pos(span.lo())
    }

    pub fn line_range_and_start_column_for_span(
        &self,
        span: swc_common::Span,
    ) -> Option<(usize, usize, usize)> {
        if span.is_dummy() {
            return None;
        }
        let (start_line, start_column) = self.line_and_column_for_pos(span.lo())?;
        let end_line = self.line_for_pos(span.hi())?;
        Some((start_line, end_line, start_column))
    }

    pub fn line_and_column_for_pos(&self, pos: BytePos) -> Option<(usize, usize)> {
        if pos == BytePos(0) {
            return None;
        }
        let (line, start) = self.locate_line(pos)?;
        let line_start = start?;
        Some((line, (pos.0 - line_start.0 + 1) as usize))
    }

    fn line_for_pos(&self, pos: BytePos) -> Option<usize> {
        if pos.is_dummy() {
            return None;
        }
        Some(self.locate_line(pos)?.0)
    }

    fn locate_line(&self, pos: BytePos) -> Option<(usize, Option<BytePos>)> {
        let index = self.files.partition_point(|file| file.start_pos <= pos);
        let file = self.files.get(index.checked_sub(1)?)?;
        let starts = &file.analyze().lines;
        let line = starts.partition_point(|&start| start <= pos);
        Some((line, line.checked_sub(1).map(|i| starts[i])))
    }
}

/// Native parser failures, retained until a caller presents or projects them.
/// SWC's error type does not implement `std::error::Error`; its syntax kind and
/// span remain accessible through `errors()` rather than a rendered cause.
#[derive(Debug, Clone, PartialEq)]
pub struct JsParseError {
    pub source_name: String,
    pub source_start: BytePos,
    pub failure: JsParseFailure,
}

#[derive(Debug, Clone, PartialEq)]
pub enum JsParseFailure {
    Fatal {
        error: swc_ecma_parser::error::Error,
        recovered: Vec<swc_ecma_parser::error::Error>,
    },
    Recovered {
        first: swc_ecma_parser::error::Error,
        rest: Vec<swc_ecma_parser::error::Error>,
    },
}

impl JsParseError {
    pub fn errors(&self) -> impl Iterator<Item = &swc_ecma_parser::error::Error> {
        let (first, rest) = match &self.failure {
            JsParseFailure::Fatal { error, recovered } => (error, recovered),
            JsParseFailure::Recovered { first, rest } => (first, rest),
        };
        std::iter::once(first).chain(rest)
    }
}

impl std::fmt::Display for JsParseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "failed to parse {}: ", self.source_name)?;
        match &self.failure {
            JsParseFailure::Fatal { error, recovered } => {
                f.write_str(&error.kind().msg())?;
                for error in recovered {
                    write!(f, "; {}", error.kind().msg())?;
                }
            }
            JsParseFailure::Recovered { first, rest } => {
                write!(
                    f,
                    "{} recoverable parser error(s): {}",
                    1 + rest.len(),
                    first.kind().msg()
                )?;
                for error in rest {
                    write!(f, "; {}", error.kind().msg())?;
                }
            }
        }
        Ok(())
    }
}

impl std::error::Error for JsParseError {}

/// Parse a module and retain its source and resolver marks. An owned source
/// string moves into the source map; a borrowed one is copied.
pub fn parse_js_module(
    source_name: &str,
    source: impl Into<String>,
) -> std::result::Result<ParsedJsModule, JsParseError> {
    let source: String = source.into();
    let cm: Lrc<SourceMap> = Default::default();
    let fm = cm.new_source_file(FileName::Custom(source_name.to_string()).into(), source);
    let (module, unresolved_mark, top_level_mark) = parse_and_resolve(source_name, &fm)?;
    Ok(ParsedJsModule {
        cm,
        module,
        unresolved_mark,
        top_level_mark,
    })
}

/// Read a source file and parse it under its own path, with the two context
/// messages callers repeat. Callers that parse under a different source name
/// (a graph-verified logical path, for example) keep their own read.
pub fn parse_js_module_file(path: &Path) -> Result<ParsedJsModule> {
    let source = fs::read_to_string(path)
        .with_context(|| format!("reading source file {}", path.display()))?;
    parse_js_module(&path.display().to_string(), source)
        .with_context(|| format!("parsing source file {}", path.display()))
}

/// Parse a module to a bare `Module` with hygiene contexts assigned.
/// The minted `Mark`s are discarded; callers that need to synthesize
/// fresh bindings should use `parse_js_module` (which preserves the
/// marks on `ParsedJsModule`) instead.
pub fn parse_js_module_ast(
    source_name: &str,
    source: &str,
) -> std::result::Result<Module, JsParseError> {
    parse_js_module(source_name, source).map(|parsed| parsed.module)
}

/// Parse a source file and run SWC's `resolver` pass to assign
/// `SyntaxContext` to every `Ident`. Returns the parsed module
/// together with the two `Mark`s the resolver used. After this point
/// `ident.to_id()` is the canonical binding identity.
///
/// Callers MUST be inside a `GLOBALS.set(...)` scope. Production
/// entry point does this in `main.rs`;
/// tests that exercise this code directly do it via
/// `with_swc_globals` in their setup.
fn parse_and_resolve(
    source_name: &str,
    fm: &swc_common::SourceFile,
) -> std::result::Result<(Module, Mark, Mark), JsParseError> {
    let mut module = parse_module_from_source_file(source_name, fm)?;
    let unresolved_mark = Mark::new();
    let top_level_mark = Mark::new();
    // `true` enables TypeScript-aware scoping (matches `default_syntax`).
    module.visit_mut_with(&mut resolver(unresolved_mark, top_level_mark, true));
    Ok((module, unresolved_mark, top_level_mark))
}

fn parse_module_from_source_file(
    source_name: &str,
    fm: &swc_common::SourceFile,
) -> std::result::Result<Module, JsParseError> {
    let lexer = Lexer::new(
        default_syntax(),
        Default::default(),
        StringInput::from(fm),
        None,
    );
    let mut parser = Parser::new_from(lexer);
    let module = parser.parse_module();
    let recovered = parser.take_errors();
    let module = match module {
        Ok(module) => module,
        Err(error) => {
            return Err(JsParseError {
                source_name: source_name.to_owned(),
                source_start: fm.start_pos,
                failure: JsParseFailure::Fatal { error, recovered },
            });
        }
    };
    let mut recovered = recovered.into_iter();
    if let Some(first) = recovered.next() {
        return Err(JsParseError {
            source_name: source_name.to_owned(),
            source_start: fm.start_pos,
            failure: JsParseFailure::Recovered {
                first,
                rest: recovered.collect(),
            },
        });
    }
    Ok(module)
}

pub fn emit_js_module(parsed: &ParsedJsModule, header_lines: &[String]) -> Result<String> {
    emit_js_module_with_comments(parsed, header_lines, &BTreeMap::new(), &BTreeMap::new())
}

/// Serialize a standalone AST `Module` (e.g. a synthesized selector built by
/// pruning a parsed module) with the same codegen as the rest of the pipeline.
/// Spans are ignored, so `DUMMY_SP` nodes are fine.
pub fn emit_module_source(module: &Module) -> Result<String> {
    let cm: Lrc<SourceMap> = Lrc::default();
    let mut buf = Vec::new();
    {
        let mut emitter = Emitter {
            cfg: Config::default(),
            cm: cm.clone(),
            comments: None,
            wr: JsWriter::new(cm, "\n", &mut buf, None),
        };
        emitter.emit_module(module)?;
    }
    Ok(String::from_utf8(buf)?.trim_end().to_string())
}

/// One top-level item as a whole module: the item goes through the same codegen
/// as a full module, which is how a synthesized or selected statement becomes the
/// source text the matcher later parses back.
pub fn emit_item_source(item: &ModuleItem) -> Result<String> {
    emit_module_source(&Module {
        span: DUMMY_SP,
        body: vec![item.clone()],
        shebang: None,
    })
}

/// Strip only **redundant** `(expr)` parenthesization, canonicalizing a module so
/// two ASTs differing only in incidental grouping emit identically — without
/// changing the parse of any **load-bearing** paren.
///
/// Most parens are syntactically insignificant grouping (`((a + b))` ⟹ `a + b`),
/// but some are not: an arrow's concise object-literal body (`() => ({ … })` —
/// dropping the paren reparses the `{` as a block), a precedence-protecting paren
/// (`(a + b) * c` — dropping it rebinds `*` over `+`; `a || (a = b())` — dropping
/// it rebinds `||` tighter than `=`). The naive "strip every `Expr::Paren`"
/// corrupted exactly these, leaving arrow-returns-object and parenthesized
/// sequence/assignment bodies un-writable as selectors; SWC's
/// codegen prints an explicit `Paren` node verbatim and does **not** re-insert a
/// required one, so dropping a load-bearing paren silently changes the parse.
///
/// Removing an `Expr::Paren` node never changes the AST's *meaning* (it is a pure
/// grouping marker) — only its *rendering*. So a paren is redundant iff dropping
/// it, emitting, and reparsing yields the same meaning tree (the AST modulo
/// grouping, which is exactly what the fact matcher compares — `chunk_facts` is
/// paren-transparent). We strip parens one at a time, each verified by
/// [`meaning_tree`] equality (`eq_ignore_span`, after clearing the per-parse
/// hygiene `SyntaxContext`s so two independent parses compare structurally); a
/// strip whose emit fails to reparse, or reparses to a different meaning tree, is a
/// load-bearing paren and is kept. Selectors are small, so the per-paren round-trip
/// is cheap.
pub fn strip_parens(module: &mut Module) {
    loop {
        let mut progressed = false;
        for paren_index in 0..count_paren_exprs(module) {
            let mut candidate = module.clone();
            strip_nth_paren_expr(&mut candidate, paren_index);
            // A load-bearing strip either fails to reparse (it produced invalid
            // syntax, e.g. `a || a = b()`) or reparses to a different meaning tree
            // (e.g. `(a + b) * c` -> `a + b * c`), so the paren is kept.
            let Ok(emitted) = emit_module_source(&candidate) else {
                continue;
            };
            let Ok(reparsed) = parse_js_module_ast("<strip-parens>", &emitted) else {
                continue;
            };
            if meaning_tree(&reparsed).eq_ignore_span(&meaning_tree(&candidate)) {
                *module = candidate;
                progressed = true;
                break;
            }
        }
        if !progressed {
            break;
        }
    }
}

/// The **meaning tree** of `module`: its AST with all `Expr::Paren` grouping
/// markers removed and per-parse hygiene `SyntaxContext`s cleared, so two trees
/// that mean the same thing modulo grouping compare equal under `eq_ignore_span`
/// regardless of how each was parsed. Removing a `Paren` node is meaning-preserving
/// (it is pure grouping), so this is the equivalence [`strip_parens`] preserves —
/// the same paren-insensitive view the fact matcher (`chunk_facts`) uses. Clearing
/// `SyntaxContext` is required because `eq_ignore_span` still compares it, and the
/// `resolver` pass mints fresh marks on every parse.
fn meaning_tree(module: &Module) -> Module {
    struct Normalizer;
    impl swc_ecma_visit::VisitMut for Normalizer {
        fn visit_mut_expr(&mut self, expr: &mut Expr) {
            expr.visit_mut_children_with(self);
            if let Expr::Paren(paren) = expr {
                *expr = (*paren.expr).clone();
            }
        }
        fn visit_mut_syntax_context(&mut self, ctxt: &mut swc_common::SyntaxContext) {
            *ctxt = swc_common::SyntaxContext::empty();
        }
    }
    let mut stripped = module.clone();
    stripped.visit_mut_with(&mut Normalizer);
    stripped
}

/// Number of `Expr::Paren` nodes in `module` (the strip candidates).
fn count_paren_exprs(module: &Module) -> usize {
    struct Counter(usize);
    impl swc_ecma_visit::Visit for Counter {
        fn visit_expr(&mut self, expr: &Expr) {
            if matches!(expr, Expr::Paren(_)) {
                self.0 += 1;
            }
            expr.visit_children_with(self);
        }
    }
    let mut counter = Counter(0);
    module.visit_with(&mut counter);
    counter.0
}

/// Unwrap the `target`-th `Expr::Paren` (preorder) in place, replacing it with its
/// inner expression. A no-op if there are fewer than `target + 1` paren nodes.
fn strip_nth_paren_expr(module: &mut Module, target: usize) {
    struct Stripper {
        index: usize,
        target: usize,
        done: bool,
    }
    impl swc_ecma_visit::VisitMut for Stripper {
        fn visit_mut_expr(&mut self, expr: &mut Expr) {
            if self.done {
                return;
            }
            if matches!(expr, Expr::Paren(_)) {
                if self.index == self.target {
                    if let Expr::Paren(paren) = expr {
                        *expr = (*paren.expr).clone();
                    }
                    self.done = true;
                    return;
                }
                self.index += 1;
            }
            expr.visit_mut_children_with(self);
        }
    }
    module.visit_mut_with(&mut Stripper {
        index: 0,
        target,
        done: false,
    });
}

/// Number of post-comma-list-split positions a top-level body item
/// produces. Mirrors the dependency-graph source-unit view: `var x = ..., y
/// = ...;` is one body item but two statement ordinals; other
/// top-level items count as one.
pub fn post_split_top_level_count(item: &ModuleItem) -> usize {
    split_var_declarators(item).map_or(1, <[VarDeclarator]>::len)
}

/// The declarators of a top-level variable declaration the source-unit view
/// splits into one source unit each, in ordinal order; `None` for every
/// single-unit item.
pub fn split_var_declarators(item: &ModuleItem) -> Option<&[VarDeclarator]> {
    let decl = match item {
        ModuleItem::Stmt(Stmt::Decl(decl)) => decl,
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(export_decl)) => &export_decl.decl,
        _ => return None,
    };
    match decl {
        Decl::Var(var) if var.decls.len() > 1 => Some(var.decls.as_slice()),
        _ => None,
    }
}

/// What a variable declaration carries independently of its declarator list:
/// the syntax context, the `var`/`let`/`const` kind and the TypeScript `declare`
/// flag. Splitting a comma list moves its declarators out, so a rewrite that
/// rebuilds one declaration per declarator reads them from this record instead
/// of the half-moved declaration.
pub struct VarDeclShape {
    pub span: Span,
    pub ctxt: SyntaxContext,
    pub kind: VarDeclKind,
    pub declare: bool,
}

impl VarDeclShape {
    pub fn of(var: &VarDecl) -> Self {
        Self {
            span: var.span,
            ctxt: var.ctxt,
            kind: var.kind,
            declare: var.declare,
        }
    }

    /// A declaration rebuilt around a different declarator list. `span` belongs
    /// to the caller: a single-declarator view takes the surviving declarator's
    /// span, while a residual comma list keeps the declaration's.
    pub fn with_decls(&self, span: Span, decls: Vec<VarDeclarator>) -> VarDecl {
        VarDecl {
            span,
            ctxt: self.ctxt,
            kind: self.kind,
            declare: self.declare,
            decls,
        }
    }
}

/// The source keyword for a `VarDeclKind` (`var` / `let` / `const`).
/// SWC's `VarDeclKind` is a foreign type, so strum can't derive this;
/// shared here so the spelling lives in one place.
pub fn var_decl_kind_str(kind: VarDeclKind) -> &'static str {
    match kind {
        VarDeclKind::Var => "var",
        VarDeclKind::Let => "let",
        VarDeclKind::Const => "const",
    }
}

/// Convert a pre-split body index to the first post-split
/// `SourceUnitOrdinal` value for that body item.
pub fn source_unit_ordinal_for_statement(
    body: &[ModuleItem],
    statement: StatementId,
) -> SourceUnitOrdinal {
    SourceUnitOrdinal(
        body[..statement.0]
            .iter()
            .map(post_split_top_level_count)
            .sum(),
    )
}

/// Inverse of [`source_unit_ordinal_for_statement`]: the pre-split body index
/// of the body item that produced post-split statement ordinal `ordinal`,
/// or `None` past the end of the body.
pub fn statement_for_source_unit_ordinal(
    body: &[ModuleItem],
    ordinal: SourceUnitOrdinal,
) -> Option<StatementId> {
    let mut running = 0usize;
    for (idx, item) in body.iter().enumerate() {
        let count = post_split_top_level_count(item);
        if ordinal.0 < running + count {
            return Some(StatementId(idx));
        }
        running += count;
    }
    None
}

/// Map many post-split ordinals in one pass over the raw body. The input
/// ordinals may be unordered and several may point into one comma-list item.
pub fn statements_for_source_unit_ordinals(
    body: &[ModuleItem],
    ordinals: &[SourceUnitOrdinal],
) -> Vec<Option<StatementId>> {
    let mut sorted: Vec<_> = ordinals.iter().copied().enumerate().collect();
    sorted.sort_by_key(|(_, ordinal)| *ordinal);
    let mut indices = vec![None; ordinals.len()];
    let mut body_index = 0;
    let mut next_ordinal = 0usize;
    for (position, ordinal) in sorted {
        while let Some(item) = body.get(body_index) {
            let after_item = next_ordinal.saturating_add(post_split_top_level_count(item));
            if ordinal.0 < after_item {
                break;
            }
            next_ordinal = after_item;
            body_index += 1;
        }
        if body_index < body.len() {
            indices[position] = Some(StatementId(body_index));
        }
    }
    indices
}

/// Emit a JS module with optional leading line comments.
///
/// `binding_comments` maps a top-level binding name to a human-readable
/// comment block (verbatim spec text — newlines preserved). For each
/// top-level item in `parsed.module.body` whose declared binding names
/// intersect the map, the comment text is split on `\n` and emitted as
/// one `// <line>` per source line immediately before the statement,
/// using SWC's leading-comment machinery. Empty input lines emit as a
/// bare `//`. Trailing whitespace on each line is trimmed.
///
/// `binding_comments` keys that match no top-level statement are
/// silently ignored — the lowerer routes its own member set into each
/// module body, so a comment-but-no-statement state isn't reachable in
/// the normal pipeline, and a test fixture that exercises it shouldn't
/// fail emission.
///
/// `leading_item_comments` maps a top-level item's `span.lo()` to a
/// comment block. The lowerer uses this for comments attached to
/// resolved anonymous statements, which have no binding name to key
/// from.
pub fn emit_js_module_with_comments(
    parsed: &ParsedJsModule,
    header_lines: &[String],
    binding_comments: &BTreeMap<String, String>,
    leading_item_comments: &BTreeMap<BytePos, String>,
) -> Result<String> {
    let comments_storage = SingleThreadedComments::default();
    let comments_handle: Option<&dyn Comments> =
        if binding_comments.is_empty() && leading_item_comments.is_empty() {
            None
        } else {
            attach_binding_comments(&parsed.module, binding_comments, &comments_storage);
            attach_leading_item_comments(leading_item_comments, &comments_storage);
            Some(&comments_storage)
        };
    let mut buf = Vec::new();
    {
        let mut emitter = Emitter {
            cfg: Config::default(),
            cm: parsed.cm.clone(),
            comments: comments_handle,
            wr: JsWriter::new(parsed.cm.clone(), "\n", &mut buf, None),
        };
        emitter.emit_module(&parsed.module)?;
    }
    let code = String::from_utf8(buf)?;
    let code = code.trim_end_matches(['\n', '\r']);
    let mut out = String::new();
    for line in header_lines {
        out.push_str(line);
        out.push('\n');
    }
    if !header_lines.is_empty() && !code.is_empty() {
        out.push('\n');
    }
    out.push_str(code);
    out.push('\n');
    Ok(out)
}

fn attach_leading_item_comments(
    leading_item_comments: &BTreeMap<BytePos, String>,
    storage: &SingleThreadedComments,
) {
    for (lo, comment_text) in leading_item_comments {
        if *lo == BytePos(0) || comment_text.is_empty() {
            continue;
        }
        for line in format_member_comment_line_texts(comment_text) {
            storage.add_leading(
                *lo,
                Comment {
                    kind: CommentKind::Line,
                    span: DUMMY_SP,
                    text: Atom::from(line),
                },
            );
        }
    }
}

/// Walk `module.body` and, for each top-level item whose declared
/// binding names overlap `binding_comments`, attach one `Line` comment
/// per source line of each matching comment text to the item's span lo
/// position. An item that declares several commented bindings (a
/// destructuring pattern) carries all their comments, in declaration order.
///
/// Comments are keyed by span lo, so top-level items that should carry
/// different comments need distinct lo positions.
///
/// Each source-text line is trimmed of trailing whitespace and emitted
/// as `// <text>`; empty lines emit as `//` so paragraph structure
/// survives. Items with `DUMMY_SP` (synthesized statements with no
/// source-anchor lo) are skipped — the lowerer always carries the
/// declaration's original span through, so this is a defensive guard,
/// not an expected case.
fn attach_binding_comments(
    module: &Module,
    binding_comments: &BTreeMap<String, String>,
    storage: &SingleThreadedComments,
) {
    for item in &module.body {
        let lo = item.span().lo();
        if lo == BytePos(0) {
            // Synthesized item without a source-anchored lo (e.g. an
            // injected import). SWC keys comments by span lo, so we
            // cannot anchor here. Skip rather than corrupt the map.
            continue;
        }
        // Empty `comment:` text emits nothing — matches the spec's
        // "absent / empty string emit nothing" rule.
        for comment_text in item_declared_names(item)
            .iter()
            .filter_map(|name| binding_comments.get(name.as_str()))
            .filter(|text| !text.is_empty())
        {
            for line in format_member_comment_line_texts(comment_text) {
                storage.add_leading(
                    lo,
                    Comment {
                        kind: CommentKind::Line,
                        span: DUMMY_SP,
                        text: Atom::from(line),
                    },
                );
            }
        }
    }
}

/// Format spec comment text into a sequence of `//`-prefixed lines.
///
/// Each input line is trimmed of trailing whitespace. Empty input
/// lines emit as `//` (no trailing space) so paragraph structure in
/// the source survives the round trip. Non-empty lines emit as
/// `// <text>`. The output is a `Vec<String>`, one entry per emitted
/// line, ready to be joined by `\n` callers.
pub fn format_comment_block_lines(text: &str) -> Vec<String> {
    format_member_comment_line_texts(text)
        .into_iter()
        .map(|body| format!("//{body}"))
        .collect()
}

/// Format spec comment text into the per-line texts SWC's `Line`-kind
/// Comment expects (the prefix `//` is added by the emitter, so each
/// entry is the *body* of one line comment, including any leading
/// space): `""` for an empty line, `" <text>"` otherwise.
fn format_member_comment_line_texts(text: &str) -> Vec<String> {
    text.split('\n')
        .map(|line| {
            let trimmed = line.trim_end();
            if trimmed.is_empty() {
                String::new()
            } else {
                format!(" {trimmed}")
            }
        })
        .collect()
}

/// Collect every top-level binding name a `ModuleItem` declares.
///
/// Covers the top-level declaration shapes the debundler lowerer
/// emits: `function`, `class`, `var`/`let`/`const` (named patterns
/// only — destructured names are also returned so a `comment:` on
/// any binding of a destructure anchors above the whole
/// statement), and the matching `export` variants. Returns an empty
/// vec for statements that bind no top-level name (expression
/// statements, side-effect calls, etc.).
fn item_declared_names(item: &ModuleItem) -> Vec<String> {
    item_decl(item)
        .map(declaration_name_strings)
        .unwrap_or_default()
}

/// Syntactic class of one top-level module item.
#[derive(
    Debug, Clone, Copy, Eq, PartialEq, Serialize, Deserialize, strum::IntoStaticStr, strum::Display,
)]
#[serde(rename_all = "snake_case")]
#[strum(serialize_all = "snake_case")]
pub enum StatementKind {
    /// `var X = ...`, `let X = ...`, `const X = ...`. RHS reads at-init.
    VarDecl,
    /// `function X() { ... }`. Hoisted; no at-init reads from body.
    FnDecl,
    /// `class X { ... }`. Extends, decorators, computed keys, and
    /// static blocks read at-init.
    ClassDecl,
    /// `export { ... }`, `export X`, etc. Lazy reads (re-exports).
    Export,
    /// `import { ... } from ...`. Linked, no at-init body code.
    Import,
    /// Bare expression / control-flow / etc. that doesn't declare a
    /// top-level binding.
    SideEffect,
}

pub fn classify_item(item: &ModuleItem) -> StatementKind {
    let decl = match item {
        ModuleItem::ModuleDecl(ModuleDecl::Import(_)) => return StatementKind::Import,
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(decl)) => &decl.decl,
        ModuleItem::ModuleDecl(_) => return StatementKind::Export,
        ModuleItem::Stmt(Stmt::Decl(decl)) => decl,
        _ => return StatementKind::SideEffect,
    };
    match decl_shape(decl) {
        Some(DeclShape::Variable) => StatementKind::VarDecl,
        Some(DeclShape::Function) => StatementKind::FnDecl,
        Some(DeclShape::Class) => StatementKind::ClassDecl,
        // An unsupported exported declaration is still an export, whereas
        // an unsupported bare declaration is a side effect to the analyzer.
        None if matches!(item, ModuleItem::ModuleDecl(_)) => StatementKind::Export,
        None => StatementKind::SideEffect,
    }
}

/// The declaration a top-level item carries, bare or under `export`.
pub fn item_decl(item: &ModuleItem) -> Option<&Decl> {
    match item {
        ModuleItem::Stmt(Stmt::Decl(decl)) => Some(decl),
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(export)) => Some(&export.decl),
        _ => None,
    }
}

pub fn item_var_decl(item: &ModuleItem) -> Option<&VarDecl> {
    match item_decl(item) {
        Some(Decl::Var(var)) => Some(var),
        _ => None,
    }
}

/// The expression a call evaluates its callee to, with grouping parentheses
/// removed. `super` and `import` callees carry no expression to read.
pub fn callee_expr(call: &CallExpr) -> Option<&Expr> {
    match &call.callee {
        Callee::Expr(callee) => Some(callee.unwrap_parens()),
        Callee::Super(_) | Callee::Import(_) => None,
    }
}

pub fn str_value(value: &Str) -> String {
    value.value.to_string_lossy().to_string()
}

pub fn set_str_value(value: &mut Str, next: String) {
    value.value = next.into();
    value.raw = None;
}

fn default_syntax() -> Syntax {
    Syntax::Typescript(TsSyntax {
        tsx: true,
        decorators: true,
        no_early_errors: true,
        ..Default::default()
    })
}

/// Construct an evaluation import. Resolution and ordering belong to the caller.
pub fn import_decl_module_item(specifiers: Vec<ImportSpecifier>, src: &str) -> ModuleItem {
    ModuleItem::ModuleDecl(ModuleDecl::Import(ImportDecl {
        span: DUMMY_SP,
        specifiers,
        src: Box::new(synthesized_str(src)),
        type_only: false,
        with: None,
        phase: ImportPhase::Evaluation,
    }))
}

/// Conservative ASCII spelling policy for generated bindings. External export
/// and property names are not bindings and must not use this reserved-word ban.
pub fn is_binding_identifier(name: &str) -> bool {
    is_identifier_name(name) && !name.is_reserved_in_any()
}

fn is_identifier_name(name: &str) -> bool {
    let mut chars = name.chars();
    chars
        .next()
        .is_some_and(|c| c.is_ascii_alphabetic() || c == '_' || c == '$')
        && chars.all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '$')
}

/// A string literal synthesized for emission: it has no source span to point at
/// and records no source text, since the emitter prints the value it carries.
pub fn synthesized_str(value: impl Into<Wtf8Atom>) -> Str {
    Str {
        span: DUMMY_SP,
        value: value.into(),
        raw: None,
    }
}

/// The same synthesized literal as an expression.
pub fn synthesized_string_literal(value: impl Into<Wtf8Atom>) -> Expr {
    Expr::Lit(Lit::Str(synthesized_str(value)))
}

/// The same synthesized literal as a non-spread call argument.
pub fn synthesized_string_argument(value: impl Into<Wtf8Atom>) -> ExprOrSpread {
    ExprOrSpread {
        spread: None,
        expr: Box::new(synthesized_string_literal(value)),
    }
}

/// A ModuleExportName accepts reserved words and string names, unlike a binding.
pub fn module_export_name_node(name: &str) -> ModuleExportName {
    if is_identifier_name(name) {
        ModuleExportName::Ident(Ident::new_no_ctxt(name.into(), DUMMY_SP))
    } else {
        ModuleExportName::Str(synthesized_str(name))
    }
}

pub fn member_property(name: &str) -> MemberProp {
    if is_identifier_name(name) {
        MemberProp::Ident(IdentName::new(name.into(), DUMMY_SP))
    } else {
        MemberProp::Computed(ComputedPropName {
            span: DUMMY_SP,
            expr: Box::new(synthesized_string_literal(name)),
        })
    }
}

/// Preserve the local binding's hygiene; the imported name is an external export name.
pub fn named_import_specifier(local: Ident, imported: &str) -> ImportSpecifier {
    let imported = (imported != local.sym.as_ref()).then(|| module_export_name_node(imported));
    ImportSpecifier::Named(ImportNamedSpecifier {
        span: DUMMY_SP,
        local,
        imported,
        is_type_only: false,
    })
}

/// Build a named export without recreating its origin identifier (and hygiene).
/// Callers choose external-name encoding and whether an alias is necessary.
pub fn named_export_specifier(
    orig: ModuleExportName,
    exported: Option<ModuleExportName>,
) -> ExportSpecifier {
    ExportSpecifier::Named(ExportNamedSpecifier {
        span: DUMMY_SP,
        orig,
        exported,
        is_type_only: false,
    })
}

/// Construct a value export, optionally forwarding from another module.
pub fn named_export_module_item(
    specifiers: Vec<ExportSpecifier>,
    source: Option<&str>,
) -> ModuleItem {
    ModuleItem::ModuleDecl(ModuleDecl::ExportNamed(NamedExport {
        span: DUMMY_SP,
        specifiers,
        src: source.map(|source| Box::new(synthesized_str(source))),
        type_only: false,
        with: None,
    }))
}

/// Whether the expression is a dotted `import.meta` property access.
/// Callers choose whether to unwrap parentheses before this check.
pub fn is_dotted_import_meta_property(expr: &Expr, name: &str) -> bool {
    matches!(
        expr,
        Expr::Member(member)
            if matches!(&*member.obj, Expr::MetaProp(meta) if meta.kind == MetaPropKind::ImportMeta)
                && matches!(&member.prop, MemberProp::Ident(prop) if prop.sym == name)
    )
}

/// Whether the constructor is spelled `Worker` or `SharedWorker`.
pub fn is_worker_constructor(node: &NewExpr) -> bool {
    matches!(&*node.callee, Expr::Ident(ident) if ident.sym == *"Worker" || ident.sym == *"SharedWorker")
}

/// The first, unspread string argument of a worker constructor.
pub fn worker_literal_source(node: &NewExpr) -> Option<&Str> {
    if !is_worker_constructor(node) {
        return None;
    }
    let first = node.args.as_ref()?.first()?;
    match first.expr.as_ref() {
        Expr::Lit(Lit::Str(source)) if first.spread.is_none() => Some(source),
        _ => None,
    }
}

/// `new URL("<source>", import.meta.url)`, the module-relative form a worker
/// URL needs at runtime.
pub fn new_url_expr(source: &str) -> Expr {
    Expr::New(NewExpr {
        span: DUMMY_SP,
        ctxt: SyntaxContext::empty(),
        callee: Box::new(Expr::Ident(Ident::new_no_ctxt("URL".into(), DUMMY_SP))),
        args: Some(vec![
            synthesized_string_argument(source),
            ExprOrSpread {
                spread: None,
                expr: Box::new(Expr::Member(MemberExpr {
                    span: DUMMY_SP,
                    obj: Box::new(Expr::MetaProp(MetaPropExpr {
                        span: DUMMY_SP,
                        kind: MetaPropKind::ImportMeta,
                    })),
                    prop: MemberProp::Ident(IdentName::new("url".into(), DUMMY_SP)),
                })),
            },
        ]),
        type_args: None,
    })
}

#[derive(Clone)]
pub enum TopLevelItemView<'a> {
    Borrowed(&'a ModuleItem),
    Owned {
        item: ModuleItem,
        provenance: SplitDeclaratorProvenance<'a>,
    },
}

/// Original parent and child coordinates for a canonical comma-list split.
/// The cloned analysis item is still the one consumed by per-source-unit
/// analysis; this borrowed origin lets source-based proofs check that item
/// against its exact original declarator without rediscovering it by name.
#[derive(Clone)]
pub struct SplitDeclaratorProvenance<'a> {
    pub parent_item: &'a ModuleItem,
    pub declarator_index: usize,
}

impl TopLevelItemView<'_> {
    pub fn as_module_item(&self) -> &ModuleItem {
        match self {
            Self::Borrowed(item) => item,
            Self::Owned { item, .. } => item,
        }
    }
}

/// View the top-level body as one statement per source unit. Multi-declarator
/// top-level `var/let/const` statements are split into N
/// single-declarator statements preserving source order; unchanged
/// statements stay borrowed so the analyzer does not clone the whole
/// app chunk just to get per-declarator ownership.
pub fn top_level_item_views(body: &[ModuleItem]) -> Vec<TopLevelItemView<'_>> {
    let mut out = Vec::with_capacity(body.len());
    for item in body {
        match item {
            ModuleItem::Stmt(Stmt::Decl(Decl::Var(var))) if var.decls.len() > 1 => {
                for (declarator_index, decl) in var.decls.iter().enumerate() {
                    let single = VarDeclShape::of(var).with_decls(decl.span, vec![decl.clone()]);
                    let item_view = ModuleItem::Stmt(Stmt::Decl(Decl::Var(Box::new(single))));
                    out.push(TopLevelItemView::Owned {
                        item: item_view,
                        provenance: SplitDeclaratorProvenance {
                            parent_item: item,
                            declarator_index,
                        },
                    });
                }
            }
            ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(export_decl)) => {
                match &export_decl.decl {
                    Decl::Var(var) if var.decls.len() > 1 => {
                        for (declarator_index, decl) in var.decls.iter().enumerate() {
                            let single =
                                VarDeclShape::of(var).with_decls(decl.span, vec![decl.clone()]);
                            let item_view =
                                ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(ExportDecl {
                                    span: decl.span,
                                    decl: Decl::Var(Box::new(single)),
                                }));
                            out.push(TopLevelItemView::Owned {
                                item: item_view,
                                provenance: SplitDeclaratorProvenance {
                                    parent_item: item,
                                    declarator_index,
                                },
                            });
                        }
                    }
                    _ => out.push(TopLevelItemView::Borrowed(item)),
                }
            }
            _ => out.push(TopLevelItemView::Borrowed(item)),
        }
    }
    out
}

pub fn collect_declared_names(item: &ModuleItem) -> BTreeSet<Id> {
    match item {
        ModuleItem::Stmt(Stmt::Decl(decl)) => declaration_names(decl),
        ModuleItem::ModuleDecl(ModuleDecl::ExportDecl(decl)) => declaration_names(&decl.decl),
        ModuleItem::ModuleDecl(ModuleDecl::ExportDefaultDecl(decl)) => match &decl.decl {
            DefaultDecl::Fn(fn_expr) => fn_expr
                .ident
                .as_ref()
                .map(|id| BTreeSet::from([id.to_id()]))
                .unwrap_or_default(),
            DefaultDecl::Class(class_expr) => class_expr
                .ident
                .as_ref()
                .map(|id| BTreeSet::from([id.to_id()]))
                .unwrap_or_default(),
            _ => BTreeSet::new(),
        },
        // `var` declarations hoist to module scope out of blocks
        // (`try { var impl = ...; } catch { var impl = ...; }`,
        // `if`, loop bodies). The enclosing top-level statement is
        // the binding's source_unit.
        ModuleItem::Stmt(stmt) => hoisted_var_ids(stmt).into_iter().collect(),
        _ => BTreeSet::new(),
    }
}

fn declaration_names(decl: &Decl) -> BTreeSet<Id> {
    declaration_ids(decl).into_iter().collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use binding_targets::{
        TargetAccessRecorder, member_root_sym, record_assign_target, record_update_target,
    };
    use swc_common::{DUMMY_SP, Spanned, SyntaxContext};
    use swc_ecma_ast::{AssignExpr, AssignTarget, Id, SimpleAssignTarget, UpdateExpr};
    use swc_ecma_visit::Visit;

    #[derive(Default)]
    struct TargetRecorder {
        binding_reads: Vec<String>,
        binding_writes: Vec<String>,
        member_writes: Vec<String>,
    }

    impl TargetAccessRecorder for TargetRecorder {
        fn record_binding_read(&mut self, id: &Id) {
            self.binding_reads.push(id.0.to_string());
        }

        fn record_binding_write(&mut self, id: &Id) {
            self.binding_writes.push(id.0.to_string());
        }

        fn record_member_write(&mut self, id: &Id) {
            self.member_writes.push(id.0.to_string());
        }
    }

    #[derive(Default)]
    struct TargetRecorderVisitor {
        recorder: TargetRecorder,
        wrapped_member_roots: Vec<String>,
    }

    impl Visit for TargetRecorderVisitor {
        fn visit_assign_expr(&mut self, assignment: &AssignExpr) {
            record_assign_target(&assignment.left, &mut self.recorder);
            if let AssignTarget::Simple(SimpleAssignTarget::Member(member)) = &assignment.left
                && matches!(member.obj.unwrap_parens(), Expr::TsAs(_))
                && let Some(root) = member_root_sym(&member.obj)
            {
                self.wrapped_member_roots.push(root.to_string());
            }
            assignment.visit_children_with(self);
        }

        fn visit_update_expr(&mut self, update: &UpdateExpr) {
            record_update_target(&update.arg, &mut self.recorder);
            update.visit_children_with(self);
        }
    }

    #[test]
    fn canonical_parser_targets_record_type_erased_wrappers() {
        with_swc_globals(|| {
            let parsed = parse_js_module(
                "wrapped-targets.ts",
                "let count = 0; const record = {}; \
                 count as any = 'wrapped'; count!++; (count satisfies any)! = 'nested'; \
                 count<string> = 'instantiated'; \
                 record.value as any = 1; (record as any).value = 2; record.value!++; \
                 (record as any).value++; count = 'plain'; record.value = 3; record.value++; \
                 count + record.value;",
            )
            .expect("TypeScript wrapped assignment and update targets parse");
            let mut visitor = TargetRecorderVisitor::default();
            parsed.module.visit_with(&mut visitor);

            assert_eq!(
                visitor.recorder.binding_writes,
                vec![
                    "count".to_string(),
                    "count".to_string(),
                    "count".to_string(),
                    "count".to_string(),
                    "count".to_string()
                ]
            );
            assert_eq!(
                visitor.recorder.binding_reads,
                vec![
                    "count".to_string(),
                    "record".to_string(),
                    "record".to_string(),
                    "record".to_string()
                ]
            );
            assert_eq!(
                visitor.recorder.member_writes,
                vec![
                    "record".to_string(),
                    "record".to_string(),
                    "record".to_string(),
                    "record".to_string(),
                    "record".to_string(),
                    "record".to_string()
                ]
            );
            assert_eq!(visitor.wrapped_member_roots, vec!["record".to_string()]);
        });
    }

    #[test]
    fn canonical_parser_optional_chain_targets_keep_existing_write_recording() {
        with_swc_globals(|| {
            // The configured parser accepts this target form. The recorder
            // must preserve its conservative member-write fact; this supplies
            // no execution or emitted-syntax acceptance proof.
            let parsed = parse_js_module("optional-target.ts", "let count = 0; count?.value = 1;")
                .expect("configured parser accepts optional-chain assignment targets");
            let mut visitor = TargetRecorderVisitor::default();
            parsed.module.visit_with(&mut visitor);
            assert!(visitor.recorder.binding_writes.is_empty());
            assert_eq!(visitor.recorder.member_writes, vec!["count".to_string()]);
        });
    }

    #[test]
    fn canonical_parser_rejects_literal_assignment_target() {
        with_swc_globals(|| {
            let error = parse_js_module("invalid-target.ts", "1 = 2;")
                .err()
                .expect("literal assignment target must fail");
            assert_eq!(error.source_name, "invalid-target.ts");
            let errors: Vec<_> = error.errors().collect();
            assert!(errors.iter().any(|diagnostic| matches!(
                diagnostic.kind(),
                swc_ecma_parser::error::SyntaxError::InvalidAssignTarget
            )));
            assert!(errors.iter().all(|diagnostic| {
                diagnostic.span().lo >= error.source_start
                    && diagnostic.span().hi.0 - error.source_start.0 <= 6
            }));
        });
    }

    fn default_export_ident(parsed: &ParsedJsModule) -> &Ident {
        parsed
            .module
            .body
            .iter()
            .find_map(|item| match item {
                ModuleItem::ModuleDecl(ModuleDecl::ExportDefaultExpr(export)) => {
                    if let Expr::Ident(ident) = &*export.expr {
                        Some(ident)
                    } else {
                        None
                    }
                }
                _ => None,
            })
            .expect("default export expression identifier")
    }

    #[test]
    fn default_export_identifier_preserves_value_and_type_resolution() {
        with_swc_globals(|| {
            let unresolved = parse_js_module(
                "unresolved-default.js",
                "import remote from './dep.js'; export default defaultRead;",
            )
            .unwrap();
            assert_eq!(
                default_export_ident(&unresolved).ctxt,
                SyntaxContext::empty().apply_mark(unresolved.unresolved_mark),
            );

            let bound = parse_js_module(
                "bound-default.js",
                "import remote from './dep.js'; const defaultValue = 1; export default defaultValue;",
            )
            .unwrap();
            let binding = bound
                .module
                .body
                .iter()
                .find_map(|item| match item {
                    ModuleItem::Stmt(Stmt::Decl(Decl::Var(declaration))) => {
                        declaration.decls.iter().find_map(|declarator| {
                            if let swc_ecma_ast::Pat::Ident(binding) = &declarator.name
                                && binding.id.sym == *"defaultValue"
                            {
                                Some(&binding.id)
                            } else {
                                None
                            }
                        })
                    }
                    _ => None,
                })
                .expect("default value binding");
            assert_eq!(default_export_ident(&bound).to_id(), binding.to_id());

            let type_only = parse_js_module(
                "type-only-default.js",
                "import remote from './dep.js'; interface TypeOnlyDefault {} export default TypeOnlyDefault;",
            )
            .unwrap();
            let type_binding = type_only
                .module
                .body
                .iter()
                .find_map(|item| match item {
                    ModuleItem::Stmt(Stmt::Decl(Decl::TsInterface(interface)))
                        if interface.id.sym == *"TypeOnlyDefault" =>
                    {
                        Some(&interface.id)
                    }
                    _ => None,
                })
                .expect("type-only binding");
            assert_eq!(
                default_export_ident(&type_only).to_id(),
                type_binding.to_id(),
            );
        });
    }

    #[test]
    fn batch_source_unit_ordinals_map_to_raw_body_items() {
        with_swc_globals(|| {
            let parsed = parse_js_module("foo.js", "const a = 1, b = 2; const c = 3;").unwrap();
            assert_eq!(
                statements_for_source_unit_ordinals(
                    &parsed.module.body,
                    &[
                        SourceUnitOrdinal(2),
                        SourceUnitOrdinal(0),
                        SourceUnitOrdinal(1),
                        SourceUnitOrdinal(9)
                    ]
                ),
                vec![
                    Some(StatementId(1)),
                    Some(StatementId(0)),
                    Some(StatementId(0)),
                    None
                ]
            );
        });
    }

    #[test]
    fn named_export_constructor_preserves_local_hygiene() {
        with_swc_globals(|| {
            let ctxt = swc_common::SyntaxContext::empty().apply_mark(swc_common::Mark::new());
            let local = Ident::new("local".into(), DUMMY_SP, ctxt);
            let ExportSpecifier::Named(specifier) = named_export_specifier(
                ModuleExportName::Ident(local.clone()),
                Some(module_export_name_node("external-name")),
            ) else {
                panic!("expected named specifier")
            };
            let ModuleExportName::Ident(orig) = specifier.orig else {
                panic!("expected local identifier")
            };
            assert_eq!(orig.to_id(), local.to_id());
            assert!(matches!(specifier.exported, Some(ModuleExportName::Str(_))));
        });
    }

    #[test]
    fn source_line_index_matches_source_map_line_numbers() {
        with_swc_globals(|| {
            let parsed = parse_js_module(
                "test.js",
                "import a from 'a';\n\nconst b =\n  a;\nexport { b };\n",
            )
            .unwrap();
            let line_index = parsed.line_index();

            for item in &parsed.module.body {
                let span = item.span();
                assert_eq!(
                    line_index.line_for_span(span),
                    Some(parsed.cm.lookup_char_pos(span.lo()).line)
                );
                assert_eq!(
                    line_index.line_range_and_start_column_for_span(span),
                    Some((
                        parsed.cm.lookup_char_pos(span.lo()).line,
                        parsed.cm.lookup_char_pos(span.hi()).line,
                        parsed.cm.lookup_char_pos(span.lo()).col.0 + 1,
                    ))
                );
            }
        });
    }

    #[test]
    fn source_line_index_ignores_dummy_spans() {
        with_swc_globals(|| {
            let parsed = parse_js_module("test.js", "const a = 1;\n").unwrap();
            let line_index = parsed.line_index();

            assert_eq!(line_index.line_for_span(DUMMY_SP), None);
            assert_eq!(
                line_index.line_range_and_start_column_for_span(DUMMY_SP),
                None
            );
        });
    }

    #[test]
    fn format_comment_block_lines_handles_multi_line_paragraph_structure() {
        // Each input line trims trailing whitespace; empty lines emit
        // as a bare `//` so paragraph breaks survive the round trip.
        assert_eq!(
            format_comment_block_lines("Line one.\n\nLine three.   \nLine four."),
            vec![
                "// Line one.".to_string(),
                "//".to_string(),
                "// Line three.".to_string(),
                "// Line four.".to_string(),
            ],
        );
    }

    #[test]
    fn format_comment_block_lines_single_line_is_a_single_entry() {
        assert_eq!(
            format_comment_block_lines("just one line"),
            vec!["// just one line".to_string()],
        );
    }

    #[test]
    fn format_comment_block_lines_empty_input_is_a_single_empty_marker() {
        // An empty `comment:` block ("") still produces one
        // line — the caller decides whether to emit it at all (the
        // lowerer skips on `Option::is_none` / empty string).
        assert_eq!(format_comment_block_lines(""), vec!["//".to_string()]);
    }

    #[test]
    fn emit_js_module_with_comments_drops_unmatched_binding_keys() {
        with_swc_globals(|| {
            let parsed = parse_js_module("test.js", "const a = 1;\nexport { a };\n").unwrap();
            let mut binding_comments = BTreeMap::new();
            binding_comments.insert("not_here".to_string(), "noise".to_string());
            let source =
                emit_js_module_with_comments(&parsed, &[], &binding_comments, &BTreeMap::new())
                    .unwrap();
            assert!(
                !source.contains("// noise"),
                "unmatched binding keys must emit no comment:\n{source}",
            );
        });
    }

    #[test]
    fn emit_js_module_uses_one_terminal_newline() {
        with_swc_globals(|| {
            let parsed =
                parse_js_module("test.js", "const value = 1;\nexport { value };\n").unwrap();
            let source = emit_js_module(&parsed, &["// generated".to_string()]).unwrap();

            assert_eq!(
                source
                    .as_bytes()
                    .iter()
                    .rev()
                    .take_while(|&&byte| byte == b'\n')
                    .count(),
                1,
                "emitted module must end with exactly one newline:\n{source:?}",
            );
            assert!(
                source.starts_with("// generated\n\n"),
                "header must stay separated from code by one blank line:\n{source}",
            );
        });
    }

    /// Round-trip `source` through parse → `strip_parens` → emit, collapsing
    /// whitespace so the assertion is on token content, not formatting.
    fn strip_parens_emit(source: &str) -> String {
        with_swc_globals(|| {
            let mut module = parse_js_module_ast("<strip-parens-test>", source).unwrap();
            strip_parens(&mut module);
            let emitted = emit_module_source(&module).unwrap();
            // The emitted selector must still be valid JS (a load-bearing strip
            // would produce a syntax error or a different tree).
            parse_js_module_ast("<strip-parens-reparse>", &emitted)
                .expect("strip_parens output must reparse");
            emitted.split_whitespace().collect::<Vec<_>>().join(" ")
        })
    }

    #[test]
    fn strip_parens_removes_redundant_grouping() {
        // Parens that are pure grouping are dropped; the canonical form is the
        // paren-free expression.
        assert_eq!(
            strip_parens_emit("const a = ((b + c));"),
            "const a = b + c;"
        );
        assert_eq!(
            strip_parens_emit("const a = (b + c) * d;"),
            "const a = (b + c) * d;"
        );
        assert_eq!(strip_parens_emit("foo((x));"), "foo(x);");
        assert_eq!(strip_parens_emit("const a = (obj).x;"), "const a = obj.x;");
    }

    // An arrow whose concise body is a parenthesized object literal
    // (`() => ({ … })`) must keep that paren: dropping it reparses the leading
    // `{` as a block, silently turning the object into a block body, and the
    // slack/minimizer normalization would corrupt arrow-returns-object
    // selectors before the matcher saw them. Redundant parens *inside* the kept
    // object body are still dropped.
    #[test]
    fn strip_parens_preserves_arrow_returned_object_literal() {
        let stripped = strip_parens_emit("const X = () => ({ k: ((1 + 2)) });");
        assert!(
            stripped.contains("=>({") || stripped.contains("=> ({"),
            "arrow object body paren must survive: {stripped}",
        );
        assert!(
            stripped.contains("k: 1 + 2"),
            "redundant inner paren must be dropped: {stripped}",
        );
        assert!(
            !stripped.contains("((1"),
            "no redundant inner paren should remain: {stripped}",
        );
    }

    // The memoized-singleton body `(instance || (instance = build()), instance)`:
    // the outer `return (…)` paren around the sequence is redundant (a `return`
    // statement parses a bare sequence the same way), but the inner
    // `(instance = build())` paren is load-bearing — dropping it rebinds `||`
    // tighter than `=`, which is a syntax error. Dropping both corrupts the
    // body and leaves this idiom and the esbuild decorate-helper un-pinnable.
    #[test]
    fn strip_parens_preserves_precedence_protecting_assignment_paren() {
        let stripped = strip_parens_emit(
            "function g() { return (instance || (instance = build()), instance); }",
        );
        assert!(
            stripped.contains("(instance = build())"),
            "the precedence-protecting inner assignment paren must survive: {stripped}",
        );
        assert!(
            stripped.contains("return instance ||"),
            "the redundant outer sequence paren must be dropped: {stripped}",
        );
    }
}

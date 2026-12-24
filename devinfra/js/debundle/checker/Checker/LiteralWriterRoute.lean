module

public import EsmSplit.CoreJS.ConstWriterLowering
public import EsmSplit.CoreJS.Modules.ConstructedOutput
public import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.CoreJS.BindingUpdate

@[expose] public section

namespace Debundle.Checker.LiteralWriterRoute

open CoreJS CoreJS.LinkedBehavior

/-- Retain the original checked local source, rather than recognizing a frozen
target by spelling after placement. -/
structure Origin where
  raw : Program
  localWriter : ConstWriterLowering.Local raw

structure Request extends Origin where
  owner : String
  provider : String

def matchUnit : SyntaxMatch.MatchEq LinkedUnit
  | (i, a, env), (j, b, other) => do
    let ⟨id⟩ ← SyntaxMatch.scalarEq i j
    let ⟨stmt⟩ ← SyntaxMatch.stmtEq a b
    let ⟨scope⟩ ← SyntaxMatch.scalarEq env other
    return ⟨id ▸ stmt ▸ scope ▸ rfl⟩

def Request.writer (r : Request) : Func :=
  let h := r.localWriter.source
  .mk h.label .normal false [] [.expr (.assign (.frozen h.x) (.num h.m))] h.site

def Request.units (r : Request) (writer home : Env) : List LinkedUnit :=
  let h := r.localWriter.source
  [(h.writerId, .funDecl r.writer, writer), (h.initId, .decl .const h.x (.num h.n), home)]

/-- Resolve *public* names in both real links, not just locals of the same spelling. -/
structure Public (r : Request) (actual : Program) (linked : CheckedLink actual World.probe []) where
  exports : EntryExports.Bindings
  resolved : EntryExports.resolve actual.entry linked.linked = .ok exports
  writer : exports.lookup r.localWriter.source.label.spelling = some r.localWriter.source.binding
  target : exports.lookup r.localWriter.source.x = some r.localWriter.source.target

def public? (r : Request) {actual} (linked : CheckedLink actual World.probe []) :
    Option (Public r actual linked) := do
  match resolved : EntryExports.resolve actual.entry linked.linked with
  | .error _ => none
  | .ok exports =>
    let .isTrue writer := decEq (exports.lookup r.localWriter.source.label.spelling) (some r.localWriter.source.binding) | none
    let .isTrue target := decEq (exports.lookup r.localWriter.source.x) (some r.localWriter.source.target) | none
    return ⟨exports, resolved, writer, target⟩

/-- Both actual linked scopes must resolve the capture to the original immutable
cell. The installed writer must contain the exact canonical function. -/
structure Routed (r : Request) (actual : Program) where
  link : CheckedLink actual World.probe []
  writer : Module
  home : Module
  env : Env
  homeEnv : Env
  sameReady : link.ready = r.localWriter.bridge.link.ready
  order : unitsOf link.linked = r.units env homeEnv
  publicSource : Public r r.raw r.localWriter.source.link
  publicCandidate : Public r actual link
  fresh : link.ready.cellAt r.localWriter.source.target = some ⟨none, false⟩
  reader : link.linked.find? (fun row => row.1.name == r.owner) = some (writer, env)
  ownerHome : link.linked.find? (fun row => row.1.name == r.provider) = some (home, homeEnv)
  request : writer.imports = [⟨r.provider, [(r.localWriter.source.x, r.localWriter.source.x)]⟩]
  exported : (r.localWriter.source.x, r.localWriter.source.x) ∈ home.exports
  initRow : home.body = [(r.localWriter.source.initId, .decl .const r.localWriter.source.x (.num r.localWriter.source.n))]
  writerRow : writer.body = (ConstWriterLowering.rows r.localWriter.source (.frozen r.localWriter.source.x)).tail
  providerCell : homeEnv.vars.lookup r.localWriter.source.x = some r.localWriter.source.target
  importedCell : env.vars.lookup r.localWriter.source.x = some r.localWriter.source.target
  hoisted : env.vars.lookup r.localWriter.source.label.spelling = some r.localWriter.source.binding
  bound : link.ready.cellAt r.localWriter.source.binding = some ⟨some (.obj r.localWriter.source.fn), r.localWriter.source.writable⟩
  closure : ∃ obj closed, link.ready.objAt r.localWriter.source.fn = some obj ∧
    obj.proxy = none ∧ obj.code = some (.closure (.mk r.localWriter.source.label .normal false []
      [.expr (.assign (.frozen r.localWriter.source.x) (.num r.localWriter.source.m))] r.localWriter.source.site) closed []) ∧
    closed.vars.lookup r.localWriter.source.x = some r.localWriter.source.target

def route? (r : Request) (p : Program) : Option (Routed r p) := do
  let h := r.localWriter.source
  guard (r.owner != r.provider && p.entry == r.provider && p.modules.length == 2)
  let l ← (checkLink p).toOption
  let ⟨(m, env), read⟩ ← (l.linked.find? (fun row => row.1.name == r.owner)).attach
  let ⟨(home, homeEnv), atHome⟩ ← (l.linked.find? (fun row => row.1.name == r.provider)).attach
  let ⟨sameReady⟩ ← StateMatch.probe l.ready r.localWriter.bridge.link.ready
  let ⟨order⟩ ← SyntaxMatch.listEq matchUnit (unitsOf l.linked) (r.units env homeEnv)
  let exportedSource ← public? r h.link
  let exportedCandidate ← public? r l
  let .isTrue fresh := decEq (l.ready.cellAt h.target) (some ⟨none, false⟩) | none
  let .isTrue req := decEq m.imports [⟨r.provider, [(h.x,h.x)]⟩] | none
  let .isTrue exported := (inferInstance : Decidable ((h.x,h.x) ∈ home.exports)) | none
  let ⟨init⟩ ← SyntaxMatch.listEq SyntaxMatch.unitEq home.body [(h.initId, .decl .const h.x (.num h.n))]
  let ⟨writer⟩ ← SyntaxMatch.listEq SyntaxMatch.unitEq m.body (ConstWriterLowering.rows h (.frozen h.x)).tail
  let .isTrue dest := decEq (homeEnv.vars.lookup h.x) (some h.target) | none
  let .isTrue src := decEq (env.vars.lookup h.x) (some h.target) | none
  let .isTrue binding := decEq (env.vars.lookup h.label.spelling) (some h.binding) | none
  let .isTrue live := decEq (l.ready.cellAt h.binding) (some ⟨some (.obj h.fn), h.writable⟩) | none
  let ⟨obj, found⟩ ← (l.ready.objAt h.fn).attach
  let .isTrue plain := decEq obj.proxy none | none
  match code : obj.code with
  | some (.closure f closed []) =>
    let ⟨funEq⟩ ← SyntaxMatch.funcEq f
      (.mk h.label .normal false [] [.expr (.assign (.frozen h.x) (.num h.m))] h.site)
    let .isTrue captured := decEq (closed.vars.lookup h.x) (some h.target) | none
    return ⟨l, m, home, env, homeEnv, sameReady, order, exportedSource, exportedCandidate, fresh, read, atHome, req, exported, init, writer, dest, src, binding, live,
      obj, closed, found, plain, funEq ▸ code, captured⟩
  | _ => none

/-- Only these two possibilities account for the complete parser report. A
routed write also has an exact raw decoded body and checked original source. -/
inductive Accounted (written : Std.TreeMap String (List String)) (physical : Except String Program) (actual : Program) : Option Request → Prop where
  | none (empty : written.toList.all (fun row => row.2.isEmpty) = true) : Accounted written physical actual none
  | routed {r} (identity : physical = .ok actual) (route : Routed r actual)
      (site : ConstructedOutput.LiteralImportWrite written actual r.owner r.localWriter.source.writerId r.localWriter.source.x) :
      Accounted written physical actual (some r)

def account (r : Option Request) (written : Std.TreeMap String (List String)) (physical : Except String Program) (actual : Program) :
    Except String (PLift (Accounted written physical actual r)) := do
  match selected : r with
  | none =>
    if empty : written.toList.all (fun row => row.2.isEmpty) then return ⟨by simpa only [selected] using Accounted.none (actual := actual) empty⟩
    ConstructedOutput.checkNoWrittenImports written
    throw "unaccounted imported write"
  | some req =>
    let ⟨identity⟩ ← ConstructedOutput.checkDecodedOutput physical actual
    let some route := route? req actual | throw "unverified imported writer cell or module"
    let ⟨site⟩ ← ConstructedOutput.checkLiteralImportWrite written actual req.owner
      req.localWriter.source.writerId req.localWriter.source.x
    return ⟨by simpa only [selected] using Accounted.routed identity route site⟩

end Debundle.Checker.LiteralWriterRoute

end

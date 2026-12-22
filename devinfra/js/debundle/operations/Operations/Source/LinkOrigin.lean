module

public import Operations.Source.Allocation

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceLinkOrigin

open CoreJS CoreJS.LinkedBehavior ModuleFiles SourceAllocation LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

/-- A hoist is rooted in the actual link of this installation with the final display.
The declaration's scope may differ from the caller's scope across a module move. -/
structure Hoist (origin : Origin c) (program : Program) where
  installed : program = p.initial.installed ∨ program = c.candidate
  linked : CheckedLink program World.probe p.final.startupDisplay
  scope : Env
  cell : Addr
  fn : Addr
  declaration : (unitsOf linked.linked).find? (·.id == origin.d.key.1) =
    some (origin.d.key.1, .funDecl origin.d.factory, scope)
  binding : scope.vars.lookup origin.d.factory.name = some cell
  bound : readCell cell linked.ready = .ok (.obj fn) linked.ready
  region : fn.region = origin.d.key.1 + 1
  live : Live linked.ready fn scope origin.d.factory

def hoist? (origin : Origin c) (program : Program)
    (installed : program = p.initial.installed ∨ program = c.candidate) :
    Option (Hoist origin program) := do
  match linked : link program (initialState World.probe program.regions p.final.startupDisplay) with
  | .ok modules ready =>
    match found : (unitsOf modules).find? (·.id == origin.d.key.1) with
    | some (unit, stmt, scope) =>
      let ⟨id⟩ ← SyntaxMatch.scalarEq unit origin.d.key.1
      let ⟨decl⟩ ← SyntaxMatch.stmtEq stmt (.funDecl origin.d.factory)
      match binding : scope.vars.lookup origin.d.factory.name with
      | some cell =>
        match bound : readCell cell ready with
        | .ok (.obj fn) after =>
          let ⟨same⟩ ← StateMatch.probe after ready
          let ⟨region⟩ ← SyntaxMatch.scalarEq fn.region (origin.d.key.1 + 1)
          match atFn : ready.objAt fn with
          | some obj =>
            if plain : obj.proxy = none then
              let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch obj.code
                (some (.closure origin.d.factory (captured scope origin.d.factory) []))
              return ⟨installed, ⟨modules, ready, linked⟩, scope, cell, fn,
                by rw [id, decl] at found; exact found, binding, by rw [same] at bound; exact bound,
                region, obj, atFn, plain, code⟩
            else none
          | none => none
        | _ => none
      | none => none
    | none => none
  | _ => none

/-- Follow the caller's binding back to that exact hoist, even for an imported
factory. Neither a same-named cell nor another closure with the same body suffices. -/
structure Resolved (h : Hoist origin program) (s : State World.probe) (caller : Env) (name : Name) : Prop where
  cell : caller.vars.lookup name = some h.cell
  callee : readVar caller name s = .ok (.obj h.fn) s
  object : s.objAt h.fn = h.linked.ready.objAt h.fn

def resolve? (h : Hoist origin program) (s : State World.probe) (caller : Env) (name : Name) :
    Option (PLift (Resolved h s caller name)) := do
  let ⟨cell⟩ ← SyntaxMatch.scalarEq (caller.vars.lookup name) (some h.cell)
  let ⟨obj⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (s.objAt h.fn) (h.linked.ready.objAt h.fn)
  match read : readVar caller name s with
  | .ok v t =>
    let ⟨value⟩ ← SyntaxMatch.scalarEq v (.obj h.fn)
    let ⟨same⟩ ← StateMatch.probe t s
    return ⟨cell, by rw [value, same] at read; exact read, obj⟩
  | _ => none

theorem Resolved.scope {h : Hoist origin program} {s caller name arg}
    (r : Resolved h s caller name) (a : Allocation origin s h.fn arg) :
    a.closed = captured h.scope origin.d.factory := by
  obtain ⟨o, found, _, code⟩ := a.factoryCode
  rw [r.object] at found
  exact (h.live.unique found code).2.1

end EsmSplit.Approaches.Operations.SourceLinkOrigin

end

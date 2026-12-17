module

public import EsmSplit.CoreJS.ProgramLink
public import EsmSplit.CoreJS.RegionFrame

public section

namespace CoreJS.ExactProjectedSwap

/-- Lexical declarations initialize their own cell. A `var` initializer is
an assignment, so it also needs an initialized, mutable target from linking. -/
def declWritable? (kind : DeclKind) (ready : State World.probe) (cell : Addr) :
    Option (PLift (kind = .var → Writable ready cell)) :=
  if isVar : kind = .var then
    if writable : writableAt ready cell then some ⟨fun _ => writable_of_writableAt writable⟩
    else none
  else some ⟨fun h => (isVar h).elim⟩

/-- Keep the actual read dependency, target region and link bounds.
Only the source address is needed at runtime for the interference check. -/
structure Alias (ready : State World.probe) (u : LinkedUnit) where
  source : Addr
  row : ∃ id kind name input env target,
    u = (id, .decl kind name (.var input), env) ∧
    env.vars.lookup name = some target ∧ env.vars.lookup input = some source ∧
    (kind = .var → Writable ready target) ∧ target.region = id + 1 ∧
    id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size

def alias? (ready : State World.probe) : (u : LinkedUnit) → Option (Alias ready u)
  | (id, .decl kind name (.var input), env) =>
    match targetLinked : env.vars.lookup name, sourceLinked : env.vars.lookup input with
    | some target, some source => do
      let ⟨writable⟩ ← declWritable? kind ready target
      if valid : target.region = id + 1 ∧ id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
        return ⟨source, id, kind, name, input, env, target, rfl, targetLinked, sourceLinked, writable, valid⟩
      else none
    | _, _ => none
  | _ => none

/-- A shared source is allowed. Neither source may be in the other
declaration's write region, and both must be live at link time. -/
inductive AliasPair (ready : State World.probe) (a b : LinkedUnit) : Prop where
  | checked (x : Alias ready a) (y : Alias ready b)
      (apart : a.id ≠ b.id) (left : x.source.region ≠ b.id + 1) (right : y.source.region ≠ a.id + 1)
      (liveX : writableAt ready x.source = true) (liveY : writableAt ready y.source = true)

def aliasPair? (ready : State World.probe) (a b : LinkedUnit) :
    Option (PLift (AliasPair ready a b)) := do
  let x ← alias? ready a
  let y ← alias? ready b
  if disjoint : a.id ≠ b.id ∧ x.source.region ≠ b.id + 1 ∧ y.source.region ≠ a.id + 1 ∧
      writableAt ready x.source = true ∧ writableAt ready y.source = true then
    return ⟨.checked x y disjoint.1 disjoint.2.1 disjoint.2.2.1 disjoint.2.2.2.1 disjoint.2.2.2.2⟩
  else none

end CoreJS.ExactProjectedSwap

end

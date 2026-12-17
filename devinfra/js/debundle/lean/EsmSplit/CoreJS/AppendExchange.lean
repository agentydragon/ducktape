module

public import EsmSplit.CoreJS.LinkedPivotStructure
public import EsmSplit.CoreJS.StringAppendPrefix
public import EsmSplit.CoreJS.RegionFrame

public section

namespace CoreJS.AppendExchange

open LinkedBehavior StringAppendSwap

/-- The closure allocates in an existing region. Only a var declaration
needs an already initialized, writable destination. -/
inductive Closure (ready : State World.probe) : LinkedUnit → Prop where
  | decl {id kind name f env dest} (linked : (env : Env).vars.lookup name = some dest)
      (writable : kind = .var → Writable ready dest)
      (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) :
      Closure ready (id, .decl kind name (.func f), env)

/-- A directional crossing in the original linked layout. The tracked text
is conditional on reaching the cut; a throwing prefix has no post-state. -/
inductive Certificate (ready : State World.probe) (pre : List LinkedUnit) : LinkedUnit → LinkedUnit → Prop where
  | append {id env x b pivot c old a} (linked : (env : Env).vars.lookup x = some c)
      (region : c.region ≠ 0) (locality : localPivotOk pivot = true) (away : c.region ≠ pivot.id + 1)
      (initial : Has ready c old) (tracked : Prefix localPivotOk c old pre (some (.str (.text a))))
      (peer : Closure ready pivot) :
      Certificate ready pre (id, .expr (.assignOp (.var x) .add (.str (.text b))), env) pivot

private def closure? (ready : State World.probe) : (u : LinkedUnit) → Option (PLift (Closure ready u))
  | (id, .decl kind name (.func _), env) => do
    let some dest := (env.vars.lookup name).attach | none
    let .isTrue rows := (inferInstance : Decidable (id+1 < ready.heap.size ∧ id+1 < ready.cells.size)) | none
    if isVar : kind = .var then
      if live : writableAt ready dest.val then return ⟨.decl dest.property (fun _ => writable_of_writableAt live) rows⟩
      else none
    else return ⟨.decl dest.property (fun h => (isVar h).elim) rows⟩
  | _ => none

def check? (ready : State World.probe) (pre : List LinkedUnit) :
    (u v : LinkedUnit) → Option (PLift (Certificate ready pre u v))
  | (_, .expr (.assignOp (.var x) .add (.str (.text _))), env), pivot => do
    let ⟨peer⟩ ← closure? ready pivot
    let some c := (env.vars.lookup x).attach | none
    if ok : c.val.region ≠ 0 ∧ localPivotOk pivot = true ∧ c.val.region ≠ pivot.id + 1 then
      match initial : ready.cellAt c.val with
      | some ⟨old, true⟩ =>
        let ⟨some (.str (.text _)), ⟨tracked⟩⟩ ← track localPivotOk c.val old pre | none
        return ⟨.append c.property ok.1 ok.2.1 ok.2.2 initial tracked peer⟩
      | _ => none
    else none
  | _, _ => none

end CoreJS.AppendExchange

end

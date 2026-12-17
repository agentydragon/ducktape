module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.EntryExports

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS

/-- The deterministic `toW` result, with its retained-slot invariant carried
alongside the executable slot and state for fixture use. -/
def handoffWitness {w : World} {s : State w} {a : Addr} {o : Obj}
    (atObj : s.objAt a = some o) :
    Σ k : Nat, Σ handed : State w,
      PLift (toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o) := by
  simp only [toW]
  split
  · rename_i k found
    exact ⟨k, s, ⟨rfl, found, atObj⟩⟩
  · rename_i fresh
    refine ⟨s.world.handed.size, _, ⟨rfl, ?_⟩⟩
    refine ⟨?_, atObj⟩
    simp [Array.findIdx?_push, fresh, Option.or]

namespace CallbackDelivery

/-- The captured lexical name need not be either public spelling. -/
structure BindingSpec where
  callback : Addr
  slot : Nat
  lexical : String
  cell : Addr
  exported : String
  alias : String

def BindingSpec.aliases (k : BindingSpec) (cells : EntryExports.Bindings) : Prop :=
  (k.exported, k.cell) ∈ cells ∧ (k.alias, k.cell) ∈ cells

def aliases (k : BindingSpec) (cells : EntryExports.Bindings) : Except String (PLift (k.aliases cells)) := do
  let .isTrue ok := (inferInstance : Decidable
    ((k.exported, k.cell) ∈ cells ∧ (k.alias, k.cell) ∈ cells)) | throw "different public cell"
  return ⟨ok⟩

def BindingSpec.captures (k : BindingSpec) (o : Obj) : Bool :=
  match o.code with
  | some (.closure _ env _) => env.vars.lookup k.lexical == some k.cell
  | _ => false

/-- Check the closure's capture and the slot actually chosen by conversion.
Both the startup cursor and machine simulation use this same handoff. -/
def BindingSpec.handoff {w : World} (k : BindingSpec) (s : State w) :
    Except String (Σ obj : Obj, Σ handed : State w, PLift
      (k.captures obj ∧ toW (.obj k.callback) s = .ok (.handle k.slot) handed ∧
        CallbackHandle.Holds handed k.slot k.callback obj)) := do
  match found : s.objAt k.callback with
  | none => throw "missing callback"
  | some obj =>
    let .isTrue captured := (inferInstance : Decidable (k.captures obj = true))
      | throw "different captured binding"
    let ⟨slot, handed, ⟨sent, held⟩⟩ := handoffWitness found
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "different handed slot"
    return ⟨obj, handed, ⟨captured, same ▸ sent, same ▸ held⟩⟩

end CallbackDelivery

end EsmSplit.Approaches.Operations

end

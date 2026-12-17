module

public import Operations.MachineObject
public import Operations.MachineRegExpDirect

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

abbrev Middle := State World.probe → LinkedUnit → State World.probe → Prop

/-- The source call may have to keep its callee outside both crossed regions.
The target call is checked again with the actual bindings after the move. -/
abbrev Resolve (ps : List HostPromise) (M : Middle) :=
  Option Nat → Option Nat → (s : State World.probe) → (u : LinkedUnit) →
    Option {b : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u // M s u b.next}

/-- Exchange a literal across a constructor and the object that captures
a reader. Save the reached writes for the independent evaluator audit. -/
structure ReaderSwap (ps : List HostPromise) (M : Middle) (s : State World.probe)
    (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b c x y z l m r q t, us = [a,b,c] ∧ vs = [x,y,z] ∧
    MachineObject.Reader s a l ∧ M l b m ∧ Write ps m c false t ∧
    Write ps s x false r ∧ MachineObject.Reader r y q ∧ M q z t
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

variable {ps : List HostPromise} {s : State World.probe} {a b c : LinkedUnit}

private abbrev RowBudget (ps : List HostPromise) :=
  MachineDeclaration.BudgetFor (HostPromise.Worlds ps)

private def worldBudget (reader : MachineDeclaration.Budget s a) : RowBudget ps s a :=
  ⟨reader.threshold, reader.next, fun fuel w _ => reader.run fuel w trivial⟩

private theorem triple (first : RowBudget ps s a) (second : RowBudget ps first.next b)
    (third : RowBudget ps second.next c) (fuel : Nat) (w : World) (hw : HostPromise.Worlds ps w)
    (d : Display) :
    Machine.runUnits fuel [a,b,c] (linkState w d s) =
      if fuel < max first.threshold (max second.threshold third.threshold) then .fuel
      else .ok () (linkState w d third.next) := by
  rw [MachinePrefix.runCons a [b,c] (first.run fuel w hw d)]
  by_cases short : fuel < first.threshold
  · rw [ite_eq_left short, ite_eq_left (by omega)]
  rw [ite_eq_right short, (MachineCapture.pair second third).run fuel w hw d]
  simp only [MachineCapture.pair,
    show fuel < max first.threshold (max second.threshold third.threshold) ↔
      fuel < max second.threshold third.threshold by omega]
  rfl

/-- Move only the literal, one exchange at a time, preserving captures
and checking the actual destination in both orders. -/
def readerSwap? (ps : List HostPromise) (M : Middle) (resolve : NativeRead ps → Resolve ps M)
    (s : State World.probe) : (us vs : List LinkedUnit) → Thunk (Option (List Nat)) →
    Option (PLift (ReaderSwap ps M s us vs))
  | [a,b,c], [x,y,z], plan => do
    guard (a.id != b.id && a.id != c.id && b.id != c.id && owned s a && owned s b && owned s c)
    let ⟨reader, first⟩ ← MachineObject.reader? s a
    -- Share only the effective binding. Every row still resolves its
    -- own expression and destination in the state reached by this order.
    let native := nativeRead ps
    let ⟨call, mid⟩ ← resolve native (some (a.id+1)) (some (c.id+1)) reader.next b
    let lit ← directWith? ps native call.next c
    let .isTrue literal := (inferInstance : Decidable (lit.native = false)) | none
    guard (plan.get == some [1,0])
    let .ok _ := MachineExchange.checkOrdered [c,a,b] [x,y,z] | none
    let moved ← directWith? ps native s x
    let .isTrue literal' := (inferInstance : Decidable (moved.native = false)) | none
    let ⟨again, next⟩ ← MachineObject.reader? moved.budget.next y
    let ⟨last, finalCall⟩ ← resolve native none none again.next z
    let .isTrue cost := (inferInstance : Decidable
      (max reader.threshold (max call.threshold lit.budget.threshold) =
        max moved.budget.threshold (max again.threshold last.threshold))) | none
    let ⟨same⟩ ← StateMatch.probe lit.budget.next last.next
    return ⟨⟨⟨a,b,c,x,y,z,reader.next,call.next,moved.budget.next,again.next,lit.budget.next,rfl,rfl,
      first,mid,literal ▸ lit.write,literal' ▸ moved.write,next,same.symm ▸ finalCall⟩, by
      intro w hw d n
      rw [triple (worldBudget (ps := ps) reader) call lit.budget _ w hw,
        triple moved.budget (worldBudget (ps := ps) again) last _ w hw]
      simp only [worldBudget, cost, same]
      rfl⟩⟩
  | _, _, _ => none

/-- A failed middle check at every reached state rules out the exchange,
independently of what the reader captured. -/
theorem readerSwap_missing (ps : List HostPromise) (M : Middle) (resolve : NativeRead ps → Resolve ps M)
    (s : State World.probe) (reader middle pivot a b c : LinkedUnit) (plan : Thunk (Option (List Nat)))
    (missing : ∀ t, resolve (nativeRead ps) (some (reader.id+1)) (some (pivot.id+1)) t middle = none) :
    readerSwap? ps M resolve s [reader,middle,pivot] [a,b,c] plan = none := by
  simp [readerSwap?, missing]

abbrev DirectReader (ps : List HostPromise) :=
  ReaderSwap ps (fun r u t => Write ps r u true t)

def directReader? (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (PLift (DirectReader ps s us vs)) :=
  readerSwap? ps (fun r u t => Write ps r u true t) (fun read _ _ r u => do
    let row ← directWith? ps read r u
    let .isTrue native := (inferInstance : Decidable (row.native = true)) | none
    return ⟨row.budget, native ▸ row.write⟩) s us vs plan

/-- The reached reader write cannot restore an excluded constructor.
The refusal is independent of the candidate captures and the proposed script. -/
theorem directReader_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x : Name) (text : JSString) (env : Env)
    (reader pivot a b c : LinkedUnit) (plan : Thunk (Option (List Nat))) :
    directReader? (HostPromise.withoutReads written ps).1 s
      [reader, (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env), pivot]
      [a,b,c] plan = none := by
  have missing := fun r => direct_after_write ps hit r id x text env
  unfold direct? at missing
  simp [directReader?, readerSwap?, missing]

end EsmSplit.Approaches.Operations.MachineRegExp

end

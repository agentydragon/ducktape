module

public import Operations.ReachedRecord
public import Operations.JointPlacementMachine
public import Operations.MachineCapture

public section

namespace EsmSplit.Approaches.Operations.RecordScalar

open CoreJS CoreJS.LinkedBehavior

/-- A literal marker has the same resolved destination in either reached store. -/
inductive Marker : LinkedUnit → Addr → Val → Prop where
  | mk {i env x e dest v} (bound : env.vars.lookup x = some dest) (lit : e.literalValue? = some v) :
      Marker (i, .decl .const x e, env) dest v

abbrev written (s : State World.probe) (dest : Addr) (v : Val) : State World.probe :=
  {s.assign dest v with region := 0}

private def Marker.budget {m dest v} (marker : Marker m dest v) (s : State World.probe) :
    MachineDeclaration.BudgetFor (HostPromise.Worlds []) s m :=
  ⟨4, written s dest v, by
    intro fuel w _ d
    cases marker with
    | @mk i env x e dest v bound lit =>
      match fuel with
      | 0 | 1 => rfl
      | n+2 =>
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, show n+2 < 4 ↔ n < 2 by omega]
        exact SharedPrefix.literalWrite (by decide) bound lit n⟩

private def budget {s r mid addr} (record : ReachedRecord.Built s r mid addr) :
    MachineDeclaration.BudgetFor (HostPromise.Worlds []) s r :=
  ⟨ReachedRecord.width r * 6 + 6, mid, fun fuel w _ d => record.machine w d fuel⟩

/-- Both allocations are tied to the same row and fresh address; only the
incoming store differs. The marker's update in the record-first order is
the final store of the marker-first order. -/
inductive First (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | mk {r m dest v mid addr} (marker : Marker m dest v)
      (first : ReachedRecord.Built s r mid addr)
      (second : ReachedRecord.Built (written s dest v) r (written mid dest v) addr) : First s r m

private def first? (s : State World.probe) : (r m : LinkedUnit) → Option (PLift (First s r m))
  | r, (j, .decl .const x e, env) => do
    let .decl .const name (.obj props) := r.stmt | none
    guard (r.id != j)
    let keys ← props.mapM (fun p => match p with
      | .init (.str text) _ => text.toString?
      | _ => none)
    guard (keys.eraseDups.length == keys.length)
    let recordCell ← r.env.vars.lookup name
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    guard (recordCell != dest && (s.cellAt dest).isSome)
    let ⟨v,lit⟩ ← e.literalValue?.attach
    let ⟨mid,addr,⟨first⟩⟩ ← ReachedRecord.build? s r
    let ⟨last,other,⟨second⟩⟩ ← ReachedRecord.build? (written s dest v) r
    let .isTrue address := (inferInstance : Decidable (other = addr)) | none
    let ⟨same⟩ ← StateMatch.probe last (written mid dest v)
    return ⟨.mk (.mk bound lit) first (address ▸ same ▸ second)⟩
  | _, _ => none

theorem First.machine {s r m} (h : First s r m) (w : World) (d : Display) (fuel : Nat) :
    Machine.runUnits fuel [r,m] (linkState w d s) = Machine.runUnits fuel [m,r] (linkState w d s) := by
  cases h with
  | @mk dest v mid addr marker first second =>
    have hw : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
    let left := MachineCapture.pair (budget first) (marker.budget mid)
    let right := MachineCapture.pair (marker.budget s) (budget second)
    rw [left.run fuel w hw d, right.run fuel w hw d]
    simp only [left, right, MachineCapture.pair, budget, Marker.budget, Nat.max_comm]

inductive Witness : State World.probe → List LinkedUnit → List LinkedUnit → Prop where
  | swap {s a b vs} (seen : First s a b ∨ First s b a) (ordered : MachineExchange.Ordered [b,a] vs) :
      Witness s [a,b] vs
  | afterLiteral {s u us rest vs dest v} (head : Marker u dest v)
      (tail : Witness (written s dest v) us rest) (ordered : MachineExchange.Ordered (u :: rest) vs) :
      Witness s (u :: us) vs

private def compare? (s : State World.probe) : (us vs : List LinkedUnit) → Option (PLift (Witness s us vs))
  | [a,b], vs => do
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    let seen ← ((first? s a b).map fun x => PLift.up (Or.inl x.down)) <|>
      ((first? s b a).map fun x => PLift.up (Or.inr x.down))
    return ⟨.swap seen.down ordered⟩
  | _, _ => none

/-- One checked lexical write runs before the proposed adjacent exchange.
The right schedule must keep its identity, statement and captured cells. -/
private def afterLiteral? (s : State World.probe) : (us vs : List LinkedUnit) → Option (PLift (Witness s us vs))
  | (id, .decl .const x e, env) :: us, v :: vs => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    guard (s.cellAt dest).isSome
    let ⟨value,lit⟩ ← e.literalValue?.attach
    let u : LinkedUnit := (id, .decl .const x e, env)
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered (u :: vs) (v :: vs)).toOption
    let ⟨tail⟩ ← compare? (written s dest value) us vs
    return ⟨.afterLiteral (.mk bound lit) tail ordered⟩
  | _, _ => none

theorem Witness.machine {s us vs} (h : Witness s us vs) :
    MachineFamily.PrefixRuns (fun _ => True) s us vs := by
  induction h with
  | swap seen ordered =>
    intro w _ d n
    rw [← ordered.runs w n]
    exact seen.elim (fun f => f.machine w d (n+2)) (fun f => (f.machine w d (n+2)).symm)

  | @afterLiteral s u us rest vs dest v head _ ordered ih =>
    intro w _ d n
    rw [← ordered.runs w n]
    have admitted : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
    have step := (head.budget s).run (n+2) w admitted d
    rw [MachinePrefix.runCons u us step, MachinePrefix.runCons u rest step]
    by_cases low : n+2 < (head.budget s).threshold <;> simp only [low, ↓reduceIte]
    exact ih w trivial d n

def check? (work : MachineFamily.Prepared p q) (plan : Option (List Nat))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work ×
      PLift (Witness work.pair.before.ready work.left work.right)) := do
  let ⟨rows⟩ ← match plan with
    | some [0] => compare? work.pair.before.ready work.left work.right
    | some [1] => afterLiteral? work.pair.before.ready work.left work.right
    | _ => none
  let saved ← JointPlacement.finishMachineFor _ work boundary rows.machine
  return (saved,⟨rows⟩)

end EsmSplit.Approaches.Operations.RecordScalar
end

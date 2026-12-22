module

public import Operations.Machine.PropertyPatch
public import Operations.Machine.OwnWrite

public section

namespace EsmSplit.Approaches.Operations.MachineProperty
open CoreJS

/-- A collision only keeps two actions ordered. Equal concrete locations
must always produce equal keys, including through different root cells. -/
def cellKey (c : Addr) := 2 * ScalarSchedule.key c
def propertyKey (a : Addr) (k : String) :=
  2 * (hash (ScalarSchedule.key a, k)).toNat + 1

inductive Patch where
  | binding (c : Addr) (v : Val)
  | own (a : Addr) (k : String) (v : Val)

def Patch.key : Patch → Nat
  | .binding c _ => cellKey c
  | .own a k _ => propertyKey a k

@[expose] def Patch.apply (p : Patch) (s : State w) : State w :=
  match p with
  | .binding c v => {s.assign c v with region := 0}
  | .own a k v => {overwrite s a k v with region := 0}

theorem Patch.commute (p q : Patch) (s : State w) (ne : p.key ≠ q.key) :
    q.apply (p.apply s) = p.apply (q.apply s) := by
  cases p <;> cases q
  · rename_i a v b u
    have diff : a ≠ b := fun h => ne (by subst b; rfl)
    exact congrArg (fun t : State w => {t with region := 0}) (s.assign_comm a b v u diff)
  · rfl
  · rfl
  · rename_i a k v b l u
    have diff : (a,k) ≠ (b,l) := fun h => ne (by cases h; rfl)
    exact congrArg (fun t : State w => {t with region := 0}) (overwrite_comm s a b k l v u diff)

structure Agree (keys : List Nat) (t : State w) (s : State u) : Prop where
  cell : ∀ a, cellKey a ∈ keys → t.cellAt a = s.cellAt a
  prop : ∀ a k, propertyKey a k ∈ keys → field t a k = field s a k

theorem Agree.mono {xs ys} {t : State w} {s : State u} (h : Agree ys t s)
    (sub : ∀ x ∈ xs, x ∈ ys) : Agree xs t s :=
  ⟨fun a ha => h.cell a (sub _ ha), fun a k ha => h.prop a k (sub _ ha)⟩

theorem Agree.across {keys} {s : State u} (t : State w) (p : Patch) (free : p.key ∉ keys) :
    Agree keys (p.apply t) s ↔ Agree keys t s := by
  have keep : Agree keys (p.apply t) t := by
    cases p with
    | binding c v =>
      exact ⟨fun a h => t.cellAt_assign_other c v a (fun eq => free (eq ▸ h)), fun _ _ _ => rfl⟩
    | own a k v =>
      exact ⟨fun _ _ => rfl,fun b l h =>
        field_other t a k v b l (fun eq => free (by cases eq; exact h))⟩
  exact ⟨fun h => ⟨fun a m => (keep.cell a m).symm.trans (h.cell a m),
      fun a k m => (keep.prop a k m).symm.trans (h.prop a k m)⟩,
    fun h => ⟨fun a m => (keep.cell a m).trans (h.cell a m),
      fun a k m => (keep.prop a k m).trans (h.prop a k m)⟩⟩

/-- Member expressions extend the dependency set at each resolved
receiver. The other leaves are pure expressions with no heap premise. -/
private structure Operand (s : State World.probe) (env : Env) (e : Expr) where
  reads : List Nat
  value : Val
  cost : Nat
  replay : ∀ {w} (t : State w), Agree reads t s → MachineProjection.Reads t env e cost value

private def operand? (s : State World.probe) (env : Env) : (e : Expr) → Option (Operand s env e)
  | .get base (.str (.text key)) => do
    let parent ← operand? s env base
    match address : parent.value with
    | .obj a =>
      match hit : field s a key with
      | some (.data v _ _ _) =>
        return ⟨propertyKey a key :: parent.reads, v, parent.cost+4, by
          intro w t agree
          have read := parent.replay t (agree.mono fun _ h => .tail _ h)
          rw [address] at read
          exact read.member fun _ => get ((agree.prop a key List.mem_cons_self).trans hit) _⟩
      | _ => none
    | _ => none
  | e => do
    let rhs ← MachineProjection.intrinsic? [] s env e
    return ⟨rhs.cells.map cellKey,rhs.value,rhs.cost,fun _ h =>
      rhs.derivation.read (by simp [StableIntrinsic.Worlds])
        fun c mem => h.cell c (List.mem_map_of_mem mem)⟩

structure Frame (s : State World.probe) (row : LinkedUnit) where
  reads : List Nat
  patch : Patch
  threshold : Nat
  replay : ∀ {w} (t : State w), Agree reads t s → ∀ fuel,
    inRegion row.id (Machine.execStmt fuel row.env row.stmt) t =
      if fuel < threshold then .fuel else .ok .normal (patch.apply t)

def frame? (s : State World.probe) : (u : LinkedUnit) → Option (Frame s u)
  | (id,.decl kind x e,env) => do
    let ⟨dest, bound, access⟩ ← MachineProjection.destination? s env x kind
    let rhs ← operand? s env e
    let reads := if kind == .var then cellKey dest :: rhs.reads else rhs.reads
    return ⟨reads, .binding dest rhs.value, rhs.cost + 3, by
      intro w t agree fuel
      have live : kind = .var → ∃ old, t.cellAt dest = some ⟨some old,true⟩ := by
        intro var
        rw [agree.cell dest (by simp [reads,var])]
        exact access.live var
      have same := agree.mono (xs := rhs.reads) fun _ h => by unfold reads; split <;> simp [h]
      have read := rhs.replay {t with region := id+1} ⟨same.cell,same.prop⟩
      exact read.declarationBudget (s := t) (id := id) bound live fuel⟩
  | (id,.expr (.assign (.member base (.str (.text key))) rhs),env) => do
    let receiver ← operand? s env base
    let ⟨.obj a,address⟩ := (⟨receiver.value,rfl⟩ : {v // receiver.value = v}) | none
    if localObj : a.region ≠ 0 then
      match hit : field s a key with
      | some (.data _ true _ _) =>
        let value ← operand? s env rhs
        return ⟨propertyKey a key :: (receiver.reads ++ value.reads), .own a key value.value,
          receiver.cost+value.cost+7+3, by
          intro w t agree fuel
          let start := {t with region := id+1}
          have left := agree.mono (xs := receiver.reads) fun _ h => .tail _ (List.mem_append_left _ h)
          have right := agree.mono (xs := value.reads) fun _ h => .tail _ (List.mem_append_right _ h)
          have read := receiver.replay start ⟨left.cell,left.prop⟩
          rw [address] at read
          have result := value.replay start ⟨right.cell,right.prop⟩
          exact MachineOwnWrite.budget (s := t) (id := id) (t := overwrite start a key value.value)
            read result (fun _ => put (s := start) localObj
              ((agree.prop a key List.mem_cons_self).trans hit) _ _) fuel⟩
      | _ => none
    else none
  | _ => none

end EsmSplit.Approaches.Operations.MachineProperty
end

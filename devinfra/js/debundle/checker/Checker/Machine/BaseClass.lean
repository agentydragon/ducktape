module

public import Checker.Machine.ClassMembers
public import Checker.Machine.ClassStatic
public import Checker.Machine.Declaration
public import Checker.Machine.Heritage
public import Checker.Machine.Object
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace Debundle.Checker.MachineDeclaration

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

private def startClass (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember) :
    M w (Env × Addr × Addr × Env) := do
  let inner ← selfScope env self name.spelling
  let (proto, c, closed) ← baseClassStart inner name ctor ms
  return (inner, proto, c, closed)

private theorem startWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : Func) (ms : List ClassMember) :
    WorldIndependent w d (startClass env name self ctor ms) (startClass env name self ctor ms) := by
  unfold startClass
  apply (wi_selfScope w env self name.spelling).bind
  intro inner
  simp only [baseClassStart, bind_assoc, pure_bind]
  apply (wi_alloc w _).bind
  intro proto
  apply (wi_alloc w _).bind
  intro c
  exact (wi_initializeObj w _ _).bind fun _ => wi_pure _ _

private theorem finishRun {w : World} {env : Env} {c dest : Addr} {x : Name} {s t : State w}
    {keys : List (Bool × PropertyKey)} {kind : DeclKind}
    (frame : Frame) (op : Nat → M w Val)
    (step : ∀ k, (Machine.run (k+1) (.ret (.keys keys), [frame, .declStmt env kind x]) : M w Ret) =
      (Next.over [.declStmt env kind x] <$> guarded (do give (.val (← op k))) >>= Machine.run k))
    (stored : (if kind == .var then writeVar env x (.obj c) else initVar env x (.obj c)) t =
      .ok () (t.assign dest (.obj c)))
    {cost : Nat}
    (finish : ∀ n, op n s =
      if n < cost then .fuel else .ok (.obj c) t)
    (n : Nat) :
    (Machine.run n (.ret (.keys keys), [frame, .declStmt env kind x]) >>= Ret.flow?) s =
      if n < max 2 cost + 1 then .fuel else .ok .normal (t.assign dest (.obj c)) := by
  cases n with
  | zero => rfl
  | succ k =>
    rw [step]
    by_cases short : k < cost
    · rw [ite_eq_left (by omega)]
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, finish, short, ↓reduceIte]
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, finish, short, ↓reduceIte]
    match k with
    | 0 => rw [ite_eq_left (by omega)]; rfl
    | j+1 =>
      change ((Next.over [] <$> guarded (do
        if kind == .var then writeVar env x (.obj c) else initVar env x (.obj c)
        give (.flow .normal))) >>= Machine.run j >>= Ret.flow?) t = _
      by_cases mutable : (kind == .var) = true
      · rw [ite_eq_left mutable] at stored ⊢
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
        cases j <;> first | rw [ite_eq_left (by omega)]; rfl | rw [ite_eq_right (by omega)]; rfl
      · rw [ite_eq_right mutable] at stored ⊢
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
        cases j <;> first | rw [ite_eq_left (by omega)]; rfl | rw [ite_eq_right (by omega)]; rfl

private theorem membersRun {G : World → Prop} {w : World} (hw : G w) {d : Display} {t : State World.probe}
    {inner : Env} {proto c : Addr} {ms : List ClassMember} {final : State w}
    (members : MachineClassMembers.Budget G inner proto c t ms) (frames : List Frame)
    (threshold : Nat) (finish : ∀ k,
      (Machine.run k (.ret (.keys members.keys), frames) >>= Ret.flow?) (linkState w d members.next) =
        if k < threshold then .fuel else .ok .normal final) (n : Nat) :
    (Machine.run n (.members inner proto c ms, frames) >>= Ret.flow?) (linkState w d t) =
      if n < members.ticks + threshold then .fuel else .ok .normal final := by
  by_cases low : n < members.ticks
  · rw [M.bind_apply, members.short w hw d _ n low, ite_eq_left (by omega)]
  obtain ⟨k, rfl⟩ : ∃ k, n = k + members.ticks := ⟨n - members.ticks, by omega⟩
  rw [M.bind_apply, members.run w hw, ← M.bind_apply, finish]
  simp only [show (k + members.ticks < members.ticks + threshold) ↔ k < threshold by omega]

private theorem classRun {G : World → Prop} {w : World} (hw : G w) {d : Display} {s : State w} {t u : State World.probe}
    {env inner closed : Env} {name : DisplayName} {self : Bool} {ctor : Func}
    {kind : DeclKind} {proto c dest : Addr} {x : Name} {ms : List ClassMember}
    (start : startClass env name self ctor ms s = .ok (inner, proto, c, closed) (linkState w d t))
    (members : MachineClassMembers.Budget G inner proto c t ms)
    (threshold : Nat) (finish : ∀ k,
      (Machine.run k (.ret (.keys members.keys), [.baseClassMembers inner name self ctor ms c closed,
        .declStmt env kind x]) >>= Ret.flow?) (linkState w d members.next) =
        if k < threshold then .fuel else .ok .normal ((linkState w d u).assign dest (.obj c))) (n : Nat) :
    Machine.execStmt (n+2) env (.decl kind x (.cls name self ctor ms)) s =
      if n < members.ticks + threshold then .fuel else .ok .normal ((linkState w d u).assign dest (.obj c)) := by
  let enter : M w Next := do
    let env' ← selfScope env self name.spelling
    let (a, b, scope) ← baseClassStart env' name ctor ms
    pure (.members env' a b ms, [.baseClassMembers env' name self ctor ms b scope])
  have made : enter s = .ok (.members inner proto c ms,
      [.baseClassMembers inner name self ctor ms c closed]) (linkState w d t) := by
    have build : enter = (startClass env name self ctor ms >>= fun (e,a,b,scope) =>
        pure (.members e a b ms, [.baseClassMembers e name self ctor ms b scope])) := by
      simp only [enter, startClass, bind_assoc, pure_bind]
    rw [build, M.bind_apply, start]
    rfl
  change ((Next.over [.declStmt env kind x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  change (Machine.run n (.members inner proto c ms, [.baseClassMembers inner name self ctor ms c closed,
    .declStmt env kind x]) >>= Ret.flow?) (linkState w d t) = _
  exact membersRun hw members _ threshold finish n

/-- A class declaration uses two ticks to enter the class expression,
a budget for the members, then a shared budget for the fields and publication. -/
def baseClassFor? (G : World → Prop) (stable : Option (PLift (MachineClassMembers.SymbolRead G)))
    (s : State World.probe) : (u : LinkedUnit) → Option (BudgetFor G s u)
  | (id, .decl kind x (.cls name self ctor ms), env) => do
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    match start : startClass env name self ctor ms {s with region := id+1} with
    | .ok (inner, proto, c, closed) t =>
      let .isTrue own := (inferInstance : Decidable (c.region ≠ 0)) | none
      let members ← MachineClassMembers.check? stable inner proto c t ms
      let ⟨cost, u, done⟩ ← MachineClassStatic.check? members.next inner name self ctor ms c closed members.keys own
      let ⟨_,written⟩ ← MachineObject.publish? u kind env x dest.val (.obj c) dest.property
      let threshold := max 2 cost + 1
      return ⟨members.ticks + threshold + 2, {u.assign dest.val (.obj c) with region := 0}, by
        intro fuel w hw d
        match fuel with
        | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
        | n + 2 =>
          have begun := startWorld w d env name self ctor ms {s with region := id+1}
          rw [start, transportResult] at begun
          have ran := classRun (u := u) hw begun members threshold
            (finishRun (keys := members.keys) (.baseClassMembers inner name self ctor ms c closed)
              (fun k => baseClassFinish (hooks w k).expr inner name self ctor ms c closed members.keys)
              (fun _ => rfl) (written w d) (done w d)) n
          change Machine.execStmt (n+2) env (.decl kind x (.cls name self ctor ms))
            {linkState w d s with region := id+1} = _ at ran
          simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
            modifyState, M.bind_apply, ran, show n+2 < members.ticks + threshold + 2 ↔ n < members.ticks + threshold by omega]
          by_cases low : n < members.ticks + threshold <;> simp only [low, ↓reduceIte] <;> rfl⟩
    | _ => none
  | _ => none

def baseClass? := baseClassFor? (fun _ => True) none

private theorem derivedStartWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : MachineHeritage.Constructor) (a p : Addr) :
    WorldIndependent w d (MachineHeritage.start env name self ctor a p)
      (MachineHeritage.start env name self ctor a p) := by
  unfold MachineHeritage.start
  apply (wi_selfScope w env self name.spelling).bind
  intro inner
  simp only [derivedClassStart, bind_assoc, pure_bind]
  apply (wi_alloc w _).bind
  intro proto
  apply (wi_alloc w _).bind
  intro c
  exact (wi_initializeObj w _ _).bind fun _ => wi_pure _ _

/-- A named parent costs two more transitions than a base class. The
remaining frames share the member, field and publication budgets. -/
def derivedClass? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl kind x (.derived name self (.var y) ms ctor), env) => do
    let .isTrue different := (inferInstance : Decidable (self → y ≠ name.spelling)) | none
    let parent ← MachineHeritage.parent? s env y
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    match start : MachineHeritage.start env name self ctor parent.base parent.proto {s with region := id+1} with
    | .ok (inner, proto, c, closed) t =>
      let .isTrue own := (inferInstance : Decidable (c.region ≠ 0)) | none
      let members ← MachineClassMembers.check? (G := fun _ => True) none inner proto c t ms
      let ⟨cost, u, done⟩ ← MachineClassStatic.derived? members.next inner name self ctor ms c closed members.keys own
      let ⟨_,written⟩ ← MachineObject.publish? u kind env x dest.val (.obj c) dest.property
      let threshold := max 2 cost + 1
      return ⟨members.ticks + threshold + 4, {u.assign dest.val (.obj c) with region := 0}, by
        intro fuel w _ d
        have begun := derivedStartWorld w d env name self ctor parent.base parent.proto {s with region := id+1}
        rw [start, transportResult] at begun
        change MachineHeritage.start env name self ctor parent.base parent.proto
          {linkState w d s with region := id+1} = .ok (inner, proto, c, closed) (linkState w d t) at begun
        have run (n : Nat) :
            CoreJS.inRegion id (Machine.execStmt (n+2+4) env (.decl kind x (.derived name self (.var y) ms ctor)))
              (linkState w d s) = if n+2 < members.ticks + threshold then .fuel
                else .ok .normal (linkState w d {u.assign dest.val (.obj c) with region := 0}) := by
          have ran := membersRun (d := d) (w := w) trivial members
            [.derivedMembers inner name self ms ctor c closed, .declStmt env kind x] threshold
            (finishRun (keys := members.keys) (.derivedMembers inner name self ms ctor c closed)
              (fun k => derivedClassFinish (hooks w k).expr inner name self ms ctor c closed members.keys)
              (fun _ => rfl) (written w d) (done w d)) (n+2)
          have enter := parent.enter kind x name self ms ctor different
            {linkState w d s with region := id+1} rfl rfl n
          rw [MachineHeritage.action, M.bind_apply, begun] at enter
          have exec := enter.trans ran
          simp only [CoreJS.inRegion, modifyState, M.bind_apply, exec]
          by_cases low : n+2 < members.ticks + threshold <;> simp only [low, ↓reduceIte] <;> rfl
        by_cases enough : 6 ≤ fuel
        · obtain ⟨n,rfl⟩ : ∃ n, fuel = n+2+4 := ⟨fuel-6, by omega⟩
          simp only [Nat.add_lt_add_iff_right]
          exact run n
        · have short := run 0
          rw [ite_eq_left (by unfold threshold; omega)] at short
          rw [ite_eq_left (by unfold threshold; omega)]
          exact Machine.Suspending.unitStep_fuel_of_le (by omega) short⟩
    | _ => none
  | _ => none

end Debundle.Checker.MachineDeclaration

end

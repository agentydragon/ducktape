module

public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.KeptPivot
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.MoveLocal
public import EsmSplit.CoreJS.PrivateFrame
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.StateMatch
public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

namespace EsmSplit.Approaches.Operations.RegistrationFrame

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

/-- A registration that exits early can strand the private write. In
particular the throw carries exactly the original error and all effects,
including callback writes, except for this single cell. -/
def Matched (a : Addr) (v : Val) (early late : Res w Unit) : Prop :=
  early = late ∨ (∀ t, late ≠ .ok () t) ∧ early = PrivateFrame.replay a v late

/-- The state observed by an uncaught exception in `ThrowsWith`. An
unexported binding can still be reachable through the thrown value. -/
def Thrown (e : Val) (out : Array String) (host : Host w)
    (view : HeapNode → Option (Obj ⊕ CoreJS.Binding)) (r : Res w Unit) : Prop :=
  ∃ t, r = .throw e t ∧ t.out = out ∧ t.world = host ∧ t.jobs = #[] ∧ View t e = view

def SameThrow (early late : Res w Unit) : Prop :=
  ∀ e out host view, Thrown e out host view early ↔ Thrown e out host view late

private theorem replay_throw {a : Addr} {roots : List (Option Addr)} {s : State w}
    {e : Val} (v : Val) (safe : SafeVal (PrivateFrame.Visible a.region) e)
    (access : Access roots (PrivateFrame.Visible a.region) s) :
    SameThrow (.throw e (s.assign a v)) (.throw e s) := by
  have hidden : View (s.assign a v) e = View s e := by
    rw [← PrivateFrame.patch s s a v (CoreJS.Preserves.refl _ _ _)]
    exact view_put (access.withCells (by simp)) safe (by
      intro node h
      cases node with
      | obj => exact h
      | cell => exact h.1) _ _
  intro err out host view
  simp only [Thrown, Res.throw.injEq]
  by_cases h : e = err
  · subst err
    simp [hidden]
    <;> rfl
  · simp [h]

/-- A stranded write is possible only on abrupt exit. Even a zero-fuel
stop or a violation must match exactly. Patches are semantic witnesses
from the frame proof, never inferred by comparing two test runs. -/
def stranded (patch : CellPatch) : Res w Unit → Res w Unit
  | .throw e t => .throw e (patch.apply t)
  | .unknown why t => .unknown why (patch.apply t)
  | r => r

def Corresponds (rows : EntryExports.Bindings) (early late : Res w Unit) : Prop :=
  ∃ patch : CellPatch, patch.Supported (fun a => ∀ name, (name, a) ∉ rows) ∧ early = stranded patch late

variable {rows more : EntryExports.Bindings} {early middle late : Res w Unit}

theorem Matched.corresponds {a v} (h : Matched a v early late)
    (hidden : ∀ name, (name, a) ∉ rows) : Corresponds rows early late := by
  rcases h with same | ⟨no, eq⟩
  · exact ⟨[], by simp [CellPatch.Supported], by rw [same]; cases late <;> rfl⟩
  · refine ⟨[(a, v)], ?_, ?_⟩
    · intro p mem
      obtain rfl := List.mem_singleton.mp mem
      exact hidden
    · rw [eq]
      cases late <;> first | rfl | exact (no _ rfl).elim

theorem Corresponds.trans (h : Corresponds rows early middle) (k : Corresponds more middle late)
    (same : rows.Perm more) : Corresponds rows early late := by
  obtain ⟨p, hp, rfl⟩ := h
  obtain ⟨q, hq, rfl⟩ := k
  refine ⟨q ++ p, ?_, ?_⟩
  · intro a mem name
    rcases List.mem_append.mp mem with l | r
    · exact fun hit => hq a l name (same.mem_iff.mp hit)
    · exact hp a r name
  · cases late <;> simp [stranded]

theorem Corresponds.normal (h : Corresponds rows early late) (t : State w) :
    early = .ok () t ↔ late = .ok () t := by
  obtain ⟨_, _, rfl⟩ := h
  cases late <;> simp [stranded]

/-- The public live bindings, heap, host (including handles), and output
survive a throw even when several private initializers were stranded. -/
theorem Corresponds.thrown {e : Val} {s : State w} (h : Corresponds rows (.throw e s) late) :
    ∃ t, late = .throw e t ∧ CellsAgree (fun a => ∃ name, (name, a) ∈ rows) s t ∧
      s.heap = t.heap ∧ s.world = t.world ∧ s.out = t.out := by
  obtain ⟨patch, hidden, eq⟩ := h
  cases late <;> simp only [stranded, Res.throw.injEq, reduceCtorEq] at eq
  all_goals try contradiction
  obtain ⟨rfl, rfl⟩ := eq
  exact ⟨_, rfl, CellPatch.agree_outside hidden (fun a priv ⟨name, mem⟩ => priv name mem) _,
    patch.apply_heap _, patch.apply_world _, patch.apply_out _⟩

theorem Matched.normal {a v} (h : Matched a v early late) (t : State w) :
    early = .ok () t ↔ late = .ok () t :=
  (h.corresponds (rows := []) (by simp)).normal t

private theorem reset {s t : State w} {us : List LinkedUnit} {n}
    (root : s.region = 0) (h : runUnits n us s = .ok () t) : t.region = 0 := by
  induction us generalizing s with
  | nil => cases h; exact root
  | cons u us ih =>
    obtain ⟨i, st, env⟩ := u
    obtain ⟨_, _, step, rest⟩ := bind_ok h
    apply ih _ rest
    simpa using congrArg State.region (runUnit_region_zero step)

private theorem literal {env : Env} {x : Name} {a : Addr} (link : env.vars.lookup x = some a)
    (b : Bool) (id n : Nat) (s : State w) (root : s.region = 0) :
    runUnits (n + 2) [(id, .decl .const x (.bool b), env)] s = .ok () (s.assign a (.bool b)) := by
  have val : evalExpr (W := w) (n+1) env (.bool b) = pure (.bool b) := rfl
  simp only [runUnits, runUnit, CoreJS.inRegion, execStmt, val, pure_bind, initVar, link]
  cases s
  simp only at root
  subst_vars
  rfl

/-- The call may reenter and write arbitrary reachable cells. The suffix
can even read the new literal: it starts in exactly the same state. -/
theorem cross {a : Addr} {env : Env} {x : Name} {roots : List (Option Addr)}
    {s : State w} {pre : List LinkedUnit} {call : LinkedUnit}
    (link : env.vars.lookup x = some a) (nz : a.region ≠ 0)
    (root : s.region = 0) (access : Access roots (PrivateFrame.Visible a.region) s)
    (prefixSafe : pre.all (PrivateFrame.permits a.region))
    (safe : PrivateFrame.permits a.region call)
    (id : Nat) (b : Bool) (tail : List LinkedUnit) (n : Nat) :
    let literal : LinkedUnit := (id, .decl .const x (.bool b), env)
    let early := runUnits (n+2) (pre ++ [literal] ++ [call] ++ tail) s
    let late := runUnits (n+2) (pre ++ [call] ++ [literal] ++ tail) s
    Matched a (.bool b) early late ∧ SameThrow early late := by
  dsimp only
  have visible := (PrivateFrame.suffix nz access pre prefixSafe (.bool b) (n+2)).2.1
  simp only [List.append_assoc, runUnits_append, M.bind_apply]
  cases hp : runUnits (n+2) pre s with
  | ok u t =>
    have root' := reset root hp
    rw [hp] at visible
    obtain ⟨replay, closed, _⟩ := PrivateFrame.suffix nz visible.2 [call] (by simpa using safe) (.bool b) (n+2)
    dsimp only
    rw [literal link b id n t root']
    dsimp only
    rw [replay]
    cases hr : runUnits (n+2) [call] t with
    | ok u r =>
      dsimp only [PrivateFrame.replay]
      rw [literal link b id n r (reset root' hr)]
      exact ⟨Or.inl rfl, fun _ _ _ _ => Iff.rfl⟩
    | throw e r =>
      rw [hr] at closed
      exact ⟨Or.inr ⟨by intro t; simp, rfl⟩, replay_throw (.bool b) closed.1 closed.2⟩
    | unknown =>
      exact ⟨Or.inr ⟨by intro t; simp, rfl⟩, by simp [SameThrow, Thrown, PrivateFrame.replay]⟩
    | fuel | violated => exact ⟨Or.inl rfl, fun _ _ _ _ => Iff.rfl⟩
  | throw | unknown | fuel | violated => exact ⟨Or.inl rfl, fun _ _ _ _ => Iff.rfl⟩

variable {p q : Program}

structure Certificate (p q : Program) where
  cell : Addr
  flag : Bool
  exports : SameExports p q
  hidden : ∀ w rows, LinkedBehavior.exports w p = some rows → ∀ name, (name, cell) ∉ rows
  runs : ∀ w display n,
    let early := runProgram w display (n+2) p
    let late := runProgram w display (n+2) q
    Matched cell (.bool flag) early late ∧ SameThrow early late

/-- The same public rows witness the entire sequence of crossings. -/
def Transfer (p q : Program) : Prop :=
  ∀ w, ∃ xs ys, exports w p = some xs ∧ exports w q = some ys ∧ xs.Perm ys ∧
    ∀ d n,
      let early := runProgram w d (n+2) p
      let late := runProgram w d (n+2) q
      Corresponds xs early late ∧ SameThrow early late

theorem Certificate.transfer (c : Certificate p q) : Transfer p q := by
  intro w
  obtain ⟨xs, ys, h, k, same⟩ := c.exports w
  exact ⟨xs, ys, h, k, same, fun d n =>
    ⟨(c.runs w d n).1.corresponds (c.hidden w xs h), (c.runs w d n).2⟩⟩

theorem Transfer.trans {r : Program} (h : Transfer p q) (k : Transfer q r) : Transfer p r := by
  intro w
  obtain ⟨xs, ys, src, left, perm, first⟩ := h w
  obtain ⟨zs, us, right, dst, perm', last⟩ := k w
  cases left.symm.trans right
  exact ⟨xs, us, src, dst, perm.trans perm', fun d n =>
    ⟨(first d n).1.trans (last d n).1 perm,
      fun e o h v => ((first d n).2 e o h v).trans ((last d n).2 e o h v)⟩⟩

theorem Transfer.normal (c : Transfer p q) : NormalEquivalent (fun _ => True) p q := by
  intro w _ d t
  obtain ⟨_, _, _, _, _, runs⟩ := c w
  constructor
  · rintro ⟨n, run, done⟩
    exact ⟨n+2, ((runs d n).1.normal t).mp (fuel_mono run done (by omega)), done⟩
  · rintro ⟨n, run, done⟩
    exact ⟨n+2, ((runs d n).1.normal t).mpr (fuel_mono run done (by omega)), done⟩

theorem Transfer.preserves (c : Transfer p q) : LinkedBehavior.Preserves (fun _ => True) p q := by
  refine ⟨c.normal, ?_⟩
  intro w _ d e out host view
  obtain ⟨_, _, _, _, _, runs⟩ := c w
  apply and_congr_right
  intro _
  refine observations_iff_of_agree_above (W := w) (display := d) (source := p) (candidate := q)
    2 (Thrown e out host view) (by simp [Thrown]) ?_
  intro n hn
  obtain ⟨m, rfl⟩ := Nat.exists_eq_add_of_le hn
  rw [Nat.add_comm 2 m]
  exact (runs d m).2 e out host view

theorem Certificate.normal (c : Certificate p q) : NormalEquivalent (fun _ => True) p q :=
  c.transfer.normal

/-- The private cell must be pending at link time, outside the public
roots, and absent from every reachable row and captured prefix binding.
Both actual schedules are checked; callers supply only a proposed cut. -/
def check? (pair : CheckedProbePair p q) (pre : List LinkedUnit) (pivot call : LinkedUnit)
    (tail : List LinkedUnit) : Option (Certificate p q) := do
  let (id, .decl .const x (.bool b), env) := pivot | none
  let ⟨cell, link⟩ ← (env.vars.lookup x).attach
  let ⟨entries, resolved⟩ ← (exports World.probe p).attach
  let roots := entries.map fun item => some item.2
  let ready := pair.before.ready
  guard (cell.region == id + 1 && ready.cellAt cell == some ⟨none, false⟩)
  let ⟨same⟩ ← StateMatch.probe pair.before.ready pair.after.ready
  let lit : LinkedUnit := (id, .decl .const x (.bool b), env)
  let ⟨first⟩ ← sameUnits? (unitsOf pair.before.linked) (pre ++ [lit] ++ [call] ++ tail)
  let ⟨second⟩ ← sameUnits? (unitsOf pair.after.linked) (pre ++ [call] ++ [lit] ++ tail)
  if valid : exportsMatchFrom pair.before pair.after ∧
      cell.region ≠ 0 ∧ ready.region = 0 ∧ accessOk ready roots (outsideRegion cell.region) ∧
      pre.all (PrivateFrame.permits cell.region) ∧ PrivateFrame.permits cell.region call then
    return ⟨cell, b, pair.sameExports valid.1, by
      intro w rows h name mem
      have same : exports w p = exports World.probe p := by
        unfold exports
        rw [(pair.before.forWorld w []).equation, pair.before.equation]
        rfl
      cases h.symm.trans (same.trans (Option.mem_def.mp resolved))
      have closed := accessOk_outsideRegion valid.2.2.2.1
      exact (closed.supplied cell (List.mem_map.mpr ⟨_, mem, rfl⟩)).1 rfl, by
      obtain ⟨_, nz, root, closed, preOk, callOk⟩ := valid
      intro w d n
      dsimp only
      rw [run_after_link _ (pair.before.forWorld w d), run_after_link _ (pair.after.forWorld w d)]
      dsimp only [CheckedLink.forWorld]
      rw [← same, runUnits_same _ first, runUnits_same _ second]
      exact cross (s := linkState w d ready) link nz root (Access.linkState (accessOk_outsideRegion closed)) preOk callOk id b tail n⟩
  none

/-- The cut is only a hint. Both whole schedules must still match. -/
def checkAt? (pair : CheckedProbePair p q) (cut : Nat) : Option (Certificate p q) := do
  let units := unitsOf pair.before.linked
  let pivot :: call :: tail := units.drop cut | none
  check? pair (units.take cut) pivot call tail

/-- Each intermediate program is checked as the exact destination of
one exchange and the source of the next. No cutoff execution is trusted. -/
def checkChain? (p q : Program) (last : Nat) :
    List (Nat × Program) → Option (PLift (Transfer p q))
  | [] => do
    let pair ← (checkProbePair p q).toOption
    return ⟨(← checkAt? pair last).transfer⟩
  | (cut, mid) :: rest => do
    let pair ← (checkProbePair p mid).toOption
    let first ← checkAt? pair cut
    let ⟨next⟩ ← checkChain? mid q last rest
    return ⟨first.transfer.trans next⟩

/-- Any accepted chain preserves entry identities and modeled endings.
The choice of intermediate programs and cut positions is unrestricted. -/
theorem checkChain_sound {last : Nat} {steps : List (Nat × Program)}
    (accepted : (checkChain? p q last steps).isSome) :
    SameExports p q ∧ LinkedBehavior.Preserves (fun _ => True) p q := by
  obtain ⟨moves⟩ := (checkChain? p q last steps).get accepted
  refine ⟨?_, moves.preserves⟩
  intro w
  obtain ⟨xs, ys, left, right, perm, _⟩ := moves w
  exact ⟨xs, ys, left, right, perm⟩

/-- A throw after the initializer is distinguishable even if no closure
could read it. Missing bindings, other errors and stops do not count. -/
def atThrow (cell : Addr) (err : Val) : Res w Unit → Option (Option Val)
  | .throw e t => if e = err then (t.cellAt cell).map (·.value) else none
  | _ => none

theorem Certificate.notAllOutcomes (c : Certificate p q) {worlds : World → Prop}
    {d : Display} {fuel : Nat} {err : Val} (hw : worlds w)
    (early : atThrow c.cell err (runProgram w d fuel p) = some (some (.bool c.flag)))
    (late : atThrow c.cell err (runProgram w d fuel q) = some none) :
    ¬ ScheduleEquivalent .allOutcomes worlds p q := by
  intro h
  rw [h w hw d fuel, late] at early
  simp at early

end EsmSplit.Approaches.Operations.RegistrationFrame

end

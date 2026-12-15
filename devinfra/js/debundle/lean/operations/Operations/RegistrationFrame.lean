module

public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.KeptPivot
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.MoveLocal
public import EsmSplit.CoreJS.PrivateFrame
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.RegistrationFrame

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

/-- A registration that exits early can strand the private write. In
particular the throw carries exactly the original error and all effects,
including callback writes, except for this single cell. -/
def Matched (a : Addr) (v : Val) (early late : Res w Unit) : Prop :=
  early = late ∨ (∀ t, late ≠ .ok () t) ∧ early = PrivateFrame.replay a v late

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
    Matched a (.bool b)
      (runUnits (n+2) (pre ++ [literal] ++ [call] ++ tail) s)
      (runUnits (n+2) (pre ++ [call] ++ [literal] ++ tail) s) := by
  dsimp only
  have visible := (PrivateFrame.suffix nz access pre prefixSafe (.bool b) (n+2)).2.1
  simp only [List.append_assoc, runUnits_append, M.bind_apply]
  cases hp : runUnits (n+2) pre s with
  | ok u t =>
    have root' := reset root hp
    rw [hp] at visible
    have replay := (PrivateFrame.suffix nz visible.2 [call] (by simpa using safe) (.bool b) (n+2)).1
    dsimp only
    rw [literal link b id n t root']
    dsimp only
    rw [replay]
    cases hr : runUnits (n+2) [call] t with
    | ok u r =>
      dsimp only [PrivateFrame.replay]
      rw [literal link b id n r (reset root' hr)]
      exact Or.inl rfl
    | throw | unknown => exact Or.inr ⟨by intro t; simp, rfl⟩
    | fuel | violated => exact Or.inl rfl
  | throw | unknown | fuel | violated => exact Or.inl rfl

variable {p q : Program}

structure Certificate (p q : Program) where
  cell : Addr
  flag : Bool
  exports : SameExports p q
  hidden : ∀ w rows, LinkedBehavior.exports w p = some rows → ∀ name, (name, cell) ∉ rows
  runs : ∀ w display n, Matched cell (.bool flag)
    (runProgram w display (n+2) p) (runProgram w display (n+2) q)

/-- The same public rows witness the entire sequence of crossings. -/
def Transfer (p q : Program) : Prop :=
  ∀ w, ∃ xs ys, exports w p = some xs ∧ exports w q = some ys ∧ xs.Perm ys ∧
    ∀ d n, Corresponds xs (runProgram w d (n+2) p) (runProgram w d (n+2) q)

theorem Certificate.transfer (c : Certificate p q) : Transfer p q := by
  intro w
  obtain ⟨xs, ys, h, k, same⟩ := c.exports w
  exact ⟨xs, ys, h, k, same, fun d n => (c.runs w d n).corresponds (c.hidden w xs h)⟩

theorem Transfer.trans {r : Program} (h : Transfer p q) (k : Transfer q r) : Transfer p r := by
  intro w
  obtain ⟨xs, ys, src, left, perm, first⟩ := h w
  obtain ⟨zs, us, right, dst, perm', last⟩ := k w
  cases left.symm.trans right
  exact ⟨xs, us, src, dst, perm.trans perm', fun d n => (first d n).trans (last d n) perm⟩

theorem Transfer.normal (c : Transfer p q) : NormalEquivalent (fun _ => True) p q := by
  intro w _ d t
  obtain ⟨_, _, _, _, _, runs⟩ := c w
  constructor
  · rintro ⟨n, run, done⟩
    exact ⟨n+2, ((runs d n).normal t).mp (fuel_mono run done (by omega)), done⟩
  · rintro ⟨n, run, done⟩
    exact ⟨n+2, ((runs d n).normal t).mpr (fuel_mono run done (by omega)), done⟩

theorem Certificate.normal (c : Certificate p q) : NormalEquivalent (fun _ => True) p q :=
  c.transfer.normal

/-- The private cell must be pending at link time, outside the public
roots, and absent from every reachable row and captured prefix binding.
Both actual schedules are checked; callers supply only a proposed cut. -/
def check? (pair : CheckedProbePair p q) (pre : List LinkedUnit) (pivot call : LinkedUnit)
    (tail : List LinkedUnit) : Option (Certificate p q) := do
  let (id, .decl .const x (.bool b), env) := pivot | none
  let some cell := env.vars.lookup x | none
  let ⟨entries, resolved⟩ ← (exports World.probe p).attach
  let roots := entries.map fun item => some item.2
  let ready := pair.before.ready
  guard (cell.region == id + 1 && ready.cellAt cell == some ⟨none, false⟩)
  let ⟨same⟩ ← StateMatch.probe pair.before.ready pair.after.ready
  let lit : LinkedUnit := (id, .decl .const x (.bool b), env)
  let ⟨first⟩ ← sameUnits? (unitsOf pair.before.linked) (pre ++ [lit] ++ [call] ++ tail)
  let ⟨second⟩ ← sameUnits? (unitsOf pair.after.linked) (pre ++ [call] ++ [lit] ++ tail)
  if valid : exportsMatchFrom pair.before pair.after ∧ env.vars.lookup x = some cell ∧
      cell.region ≠ 0 ∧ ready.region = 0 ∧ accessOk ready roots (outsideRegion cell.region) ∧
      pre.all (PrivateFrame.permits cell.region) ∧ PrivateFrame.permits cell.region call then
    return ⟨cell, b, pair.sameExports valid.1, by
      intro w rows h name mem
      have same : exports w p = exports World.probe p := by
        unfold exports
        rw [(pair.before.forWorld w []).equation, pair.before.equation]
        rfl
      cases h.symm.trans (same.trans (Option.mem_def.mp resolved))
      have closed := accessOk_outsideRegion valid.2.2.2.2.1
      exact (closed.supplied cell (List.mem_map.mpr ⟨_, mem, rfl⟩)).1 rfl, by
      obtain ⟨_, link, nz, root, closed, preOk, callOk⟩ := valid
      intro w d n
      rw [run_after_link _ (pair.before.forWorld w d), run_after_link _ (pair.after.forWorld w d)]
      change Matched _ _
        (runUnits _ (unitsOf pair.before.linked) (linkState w d pair.before.ready))
        (runUnits _ (unitsOf pair.after.linked) (linkState w d pair.after.ready))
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

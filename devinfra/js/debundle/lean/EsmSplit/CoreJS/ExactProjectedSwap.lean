import EsmSplit.CoreJS.CellFootprint
import EsmSplit.CoreJS.EvaluatorFrame
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.PrefixProjection
import EsmSplit.CoreJS.ReadyCompletion

/-! Exact adjacent exchanges of primitive and function initializers. Prefix
projection can prove that a linked read has the same bounded behavior as a
closed expression. No projection or swap evaluates a retained operation. -/

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

private structure Closed (expr : Expr) where
  value : Val
  result : ∀ (w : World) fuel env,
    (evalExpr (W := w) fuel env expr = outOfFuel) ∨
      evalExpr (W := w) fuel env expr = pure value

private def checkClosed : (expr : Expr) → Option (Closed expr)
  | .undef => some ⟨.undef, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .null => some ⟨.null, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .bool b => some ⟨.bool b, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .num n => some ⟨.num n, fun _ f _ => by cases f; exact .inl rfl; exact .inr rfl⟩
  | .str s => some ⟨.str s, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .binary op x y => do
    guard op.numberArithmetic
    let a ← checkClosed x
    let b ← checkClosed y
    match opResult : binop op a.value b.value with
    | .ok (.num v) =>
      return ⟨.num v, by
        intro w fuel env
        cases fuel with
        | zero => exact .inl rfl
        | succ fuel =>
          rw [evalExpr]
          rcases a.result w fuel env with exhausted | value
          · rw [exhausted]; exact .inl rfl
          rw [value, pure_bind]
          rcases b.result w fuel env with exhausted | value
          · rw [exhausted]; exact .inl rfl
          rw [value, pure_bind, binop_numericResult opResult w.hostObject]; exact .inr rfl⟩
    | _ => none
  -- A projected own read `.seq .undef literal`.
  | .seq x y => do
    let a ← checkClosed x
    let b ← checkClosed y
    return ⟨b.value, by
      intro w fuel env
      cases fuel with
      | zero => exact .inl rfl
      | succ fuel =>
        rw [evalExpr]
        rcases a.result w fuel env with exhausted | value
        · rw [exhausted]; exact .inl rfl
        rw [value, pure_bind]
        exact b.result w fuel env⟩
  | _ => none

private theorem runDecl {w : World} {expr : Expr} (closed : Closed expr)
    {env : Env} {kind : DeclKind} {name : Name} {cell : Addr}
    (linked : env.vars.lookup name = some cell) (fuel id : Nat) :
    ((runUnit (W := w) fuel env id (.decl kind name expr)) = outOfFuel) ∨
      ∀ s : State w, (kind = .var → Writable s cell) →
        runUnit fuel env id (.decl kind name expr) s =
          .ok .normal { s.assign cell closed.value with region := 0 } := by
  cases fuel with
  | zero => exact .inl rfl
  | succ fuel =>
    rcases closed.result w fuel env with exhausted | value
    · left
      funext s
      cases kind <;> simp only [runUnit, inRegion, execStmt, exhausted, M.bind_apply] <;> rfl
    · right
      intro s writable
      cases kind with
      | let_
      | «const» =>
        simp only [runUnit, inRegion, execStmt, value, pure_bind, initVar, linked]
        rfl
      | var =>
        obtain ⟨old, found⟩ := writable rfl
        have active : ({ s with region := id + 1 } : State w).cellAt cell =
            some { value := some old, mutable := true } := found
        simp only [runUnit, inRegion_result, execStmt, value, pure_bind, writeVar, linked,
          M.bind_apply, getState, active]
        rfl

/-- The common prefix can end abruptly. When the swap is reached, each
initializer either exhausts its bound or writes its own distinct cell. If
either exhausts, CoreJS returns the same state-free `Res.fuel`. Otherwise
the suffix receives the same complete state in both schedules. -/
private theorem commute {w : World} {e f : Expr} {envX envY : Env} {x y : Name}
    {kindX kindY : DeclKind} {cx cy : Addr} (first : Closed e) (second : Closed f)
    (hx : envX.vars.lookup x = some cx) (hy : envY.vars.lookup y = some cy) (distinct : cx ≠ cy)
    (i j fuel : Nat) (pre tail : List LinkedUnit) {s : State w}
    (wx : kindX = .var → Writable s cx) (wy : kindY = .var → Writable s cy) :
    runUnits fuel (pre ++ (i, .decl kindX x e, envX) :: (j, .decl kindY y f, envY) :: tail) s =
      runUnits fuel (pre ++ (j, .decl kindY y f, envY) :: (i, .decl kindX x e, envX) :: tail) s := by
  simp only [runUnits_append, M.bind_apply]
  cases ranPrefix : runUnits fuel pre s with
  | throw | unknown | fuel | violated => rfl
  | ok done state =>
    cases done
    have xWritable (hv : kindX = .var) := runUnits_preservesWritable ranPrefix (wx hv)
    have yWritable (hv : kindY = .var) := runUnits_preservesWritable ranPrefix (wy hv)
    simp only [runUnits, M.bind_apply]
    rcases runDecl (w := w) (kind := kindX) first hx fuel i with stopX | runX <;>
      rcases runDecl (w := w) (kind := kindY) second hy fuel j with stopY | runY
    · rw [stopX, stopY]
    · rw [stopX, runY state yWritable]; rfl
    · rw [stopY, runX state xWritable]; rfl
    · let afterX := { state.assign cx first.value with region := 0 }
      let afterY := { state.assign cy second.value with region := 0 }
      have yAfterX (hv : kindY = .var) : Writable afterX cy :=
        State.assign_writable state cx first.value cy (yWritable hv)
      have xAfterY (hv : kindX = .var) : Writable afterY cx :=
        State.assign_writable state cy second.value cx (xWritable hv)
      have nextX := runX afterY xAfterY
      have nextY := runY afterX yAfterX
      dsimp only [afterY] at nextX
      dsimp only [afterX] at nextY
      simp only [runX state xWritable, runY state yWritable, nextX, nextY]
      have same := congrArg (fun t : State w => { t with region := 0 })
        (State.assign_comm state cx cy first.value second.value distinct)
      exact congrArg (runUnits fuel tail) same

/-- Lexical declarations initialize their own cell. A `var` initializer is
an assignment, so it also needs an initialized, mutable target from linking. -/
private def declWritable? (kind : DeclKind) (ready : State World.probe) (cell : Addr) :
    Option (PLift (kind = .var → Writable ready cell)) :=
  if isVar : kind = .var then
    if writable : writableAt ready cell then some ⟨fun _ => writable_of_writableAt writable⟩
    else none
  else some ⟨fun h => (isVar h).elim⟩

private def checkSwap (ready : State World.probe) (before after : List LinkedUnit) :
    Option (PLift (∀ w display n, runUnits n before (linkState w display ready) =
      runUnits n after (linkState w display ready))) := do
  let index ← (before.zip after).findIdx? fun (u, v) => u.id != v.id
  let pre := before.take index
  match rest : before.drop index with
  | (i, .decl kindX x e, envX) :: (j, .decl kindY y f, envY) :: tail =>
    let a ← checkClosed e
    let b ← checkClosed f
    match hx : envX.vars.lookup x, hy : envY.vars.lookup y with
    | some cx, some cy =>
      if distinct : cx ≠ cy then
        let ⟨writableX⟩ ← declWritable? kindX ready cx
        let ⟨writableY⟩ ← declWritable? kindY ready cy
        let ⟨same⟩ ← sameUnits?
          (pre ++ (j, .decl kindY y f, envY) :: (i, .decl kindX x e, envX) :: tail) after
        return ⟨by
          intro w display fuel
          have split := List.take_append_drop index before
          rw [rest] at split
          have wx : kindX = .var → Writable (linkState w display ready) cx := writableX
          have wy : kindY = .var → Writable (linkState w display ready) cy := writableY
          rw [← split, commute a b hx hy distinct i j fuel pre tail wx wy, runUnits_same fuel same]⟩
      else none
    | _, _ => none
  | _ => none

/-- Check the actual linked schedules after proof-only projection, then
transport equality back to the original units, including the opaque suffix. -/
def check (pivots : Std.HashSet Nat) (ready : State World.probe) (before after : List LinkedUnit)
    (factLimit := PrefixProjection.defaultFactLimit) :
    Option (PLift (∀ w display n, runUnits n before (linkState w display ready) =
      runUnits n after (linkState w display ready))) := do
  let ⟨left, ⟨source⟩⟩ := PrefixProjection.prepareExact pivots ready before factLimit
  let ⟨right, ⟨candidate⟩⟩ := PrefixProjection.prepareExact pivots ready after factLimit
  let ⟨swap⟩ ← checkSwap ready left right
  return ⟨fun w display n => (source w display n).trans ((swap w display n).trans (candidate w display n).symm)⟩

/-- Insertion into the requested order. Each inversion contributes exactly
one adjacent exchange. Positions refer to the schedule after prior exchanges. -/
private def exchanges (remaining : List Nat) (start : Nat) : List Nat → Option (List Nat)
  | [] => if remaining.isEmpty then some [] else none
  | id :: ids => do
    let width ← remaining.findIdx? (· == id)
    let more ← exchanges (remaining.erase id) (start + 1) ids
    return ((List.range width).reverse.map (start + ·)) ++ more

/-- Why a schedule was refused, and the units it names. -/
structure ExchangeRefusal where
  reason : String
  units : List Nat := []

instance : Coe String ExchangeRefusal := ⟨fun reason => { reason }⟩

private abbrev EqualRuns (ready : State World.probe) (a b : List LinkedUnit) :=
  ∀ w display n, runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)

/-- At a given bound the unit exhausts fuel in every state, or completes after
every successful linked prefix. The prefix may already have run the other unit. -/
private def Uniform (ready : State World.probe) (u : LinkedUnit) :=
  ∀ w n, unitStep (W := w) n u = outOfFuel ∨
    ∀ display pre (s : State w), runUnits n pre (linkState w display ready) = .ok () s →
      ∃ f t, unitStep n u s = .ok f t

private theorem sizedAfterPrefix {ready : State World.probe} {r : Nat}
    (heap : r + 1 < ready.heap.size) (cells : r + 1 < ready.cells.size) {s : State w}
    (run : runUnits n pre (linkState w display ready) = .ok () s) :
    Sized { s with region := r + 1 } := by
  obtain ⟨hh, hc⟩ := runUnits_preservesRegionCounts run
  exact ⟨by change (s.heap[r + 1]?).isSome; simp [hh, heap, linkState],
    by change (s.cells[r + 1]?).isSome; simp [hc, cells, linkState], Nat.succ_ne_zero _⟩

private def uniform? (ready : State World.probe) : (u : LinkedUnit) → Option (PLift (Uniform ready u))
  | (id, .decl kind name e, env) => do
    match linked : env.vars.lookup name with
    | none => none
    | some c =>
      let ⟨writable⟩ ← declWritable? kind ready c
      match shape : e with
      | .func fn =>
        if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
          return ⟨by
            subst e
            intro w n
            match n with
            | 0 => exact .inl rfl
            | 1 => exact .inl (by cases kind <;> rfl)
            | n + 2 =>
              right
              intro display pre s run
              have initial : kind = .var → Writable (linkState w display ready) c := writable
              have own : DeclReady env kind name { s with region := id + 1 } :=
                ⟨c, linked, fun hk => (show Writable s c from runUnits_preservesWritable run (initial hk))⟩
              obtain ⟨f, t, h, _⟩ := decl_completes (e := .func fn) rfl rfl
                (n := n + 2) (by change 1 + 1 ≤ n + 2; omega) env _
                (sizedAfterPrefix rows.1 rows.2 run) (by simp [Initialized, Expr.readsNow])
                (by simp [Keyed, Expr.keyReads]) own
              exact ⟨f, _, runUnit_of h⟩⟩
        else none
      | _ =>
        let closed ← checkClosed e
        return ⟨by
          intro w n
          rcases runDecl (w := w) (kind := kind) closed linked n id with stop | done
          · exact .inl stop
          · right
            intro display pre s run
            have initial : kind = .var → Writable (linkState w display ready) c := writable
            exact ⟨_, _, done s fun hk => runUnits_preservesWritable run (initial hk)⟩⟩
  | _ => none

private def closureUnit (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ _ (.func _) => true
  | _ => false

/-- Each declaration writes only its own region. In particular, storing a
captured cell address in a closure does not read the value in that cell. On
success locality replays both steps with exactly the same allocation and full
final state. On exhaustion neither order returns a state. -/
private def checkClosureSwap (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  guard (closureUnit a || closureUnit b)
  if valid : a.id ≠ b.id ∧ localPivotOk a = true ∧ localPivotOk b = true then
    let ⟨first⟩ ← uniform? ready a
    let ⟨second⟩ ← uniform? ready b
    return ⟨by
      intro w display n
      simp only [runUnits_append, M.bind_apply]
      cases run : runUnits n pre (linkState w display ready) with
      | throw | unknown | fuel | violated => rfl
      | ok _ s =>
        simp only [runUnits_cons_apply]
        rcases first w n with stopA | okA <;> rcases second w n with stopB | okB
        · rw [stopA, stopB]
        · obtain ⟨f, t, step⟩ := okB display pre s run
          rw [stopA, step]; rfl
        · obtain ⟨f, t, step⟩ := okA display pre s run
          rw [stopB, step]; rfl
        · obtain ⟨f, t, stepA⟩ := okA display pre s run
          have afterA : runUnits n (pre ++ [a]) (linkState w display ready) = .ok () t := by
            simp only [runUnits_append, M.bind_apply, run, runUnits_cons_apply, stepA]
            rfl
          obtain ⟨g, final, stepB⟩ := okB display _ t afterA
          obtain ⟨t', stepB', stepA'⟩ :=
            local_units_commute valid.1 (localPivotOk_sound valid.2.1 n)
              (localPivotOk_sound valid.2.2 n) nofun nofun s t final f g stepA stepB
          simp only [unitStep] at stepA stepB ⊢
          simp only [stepA, stepB, stepB', stepA']⟩
  else none

/-- Prove each step in its current prefix. Its untouched suffix receives the
same bounded result, even if the prefix throws or exhausts fuel. -/
private def replay (ready : State World.probe) (units : List LinkedUnit) :
    List Nat → Except ExchangeRefusal (Σ out : List LinkedUnit, PLift (EqualRuns ready units out))
  | [] => return ⟨units, ⟨fun _ _ _ => rfl⟩⟩
  | index :: rest => do
    match restEq : units.drop index with
    | a :: b :: tail =>
      let pre := units.take index
      let some ⟨step⟩ := checkClosureSwap ready pre a b <|>
          check {} ready (pre ++ [a, b]) (pre ++ [b, a]) (index + 2) |
        throw { reason := s!"move changes executable source order: cannot exchange units {a.id} and {b.id}"
                units := [a.id, b.id] }
      let next := pre ++ b :: a :: tail
      let ⟨out, ⟨more⟩⟩ ← replay ready next rest
      return ⟨out, ⟨by
        intro w display n
        refine Eq.trans ?_ (more w display n)
        have h := List.take_append_drop index units
        -- Expose the common suffix so the checked prefix equality rewrites the bind.
        rw [restEq] at h
        have split : units = (pre ++ [a, b]) ++ tail := by simpa [pre] using h.symm
        have moved : next = (pre ++ [b, a]) ++ tail := by simp [next]
        rw [split, moved]
        rw [runUnits_append n (pre ++ [a, b]) tail, runUnits_append n (pre ++ [b, a]) tail]
        simp only [M.bind_apply, step w display n]⟩⟩
    | _ => throw ("exchange index outside linked schedule" : ExchangeRefusal)

/-- Check the complete requested schedule and its final lexical captures.
Projected expressions are discarded after each proof. -/
def checkSchedule (ready : State World.probe) (before after : List LinkedUnit) :
    Except ExchangeRefusal (PLift (EqualRuns ready before after)) := do
  let some script := exchanges (before.map (·.id)) 0 (after.map (·.id)) |
    throw ("move does not enumerate the original executable units" : ExchangeRefusal)
  let ⟨out, ⟨runs⟩⟩ ← replay ready before script
  let some ⟨same⟩ := sameUnits? out after |
    throw ("move changes executable source order or captures" : ExchangeRefusal)
  return ⟨fun w display n => (runs w display n).trans (congrFun (runUnits_same n same) _)⟩

end CoreJS.ExactProjectedSwap

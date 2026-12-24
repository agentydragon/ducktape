module

public import Checker.Machine.Footprint.Interpreter
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! One proved footprint per linked statement. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine HostFree

variable {s : State World.probe} {a b u : LinkedUnit}

/-- How a statement ends, with the region it leaves current. A throw keeps
the statement's own region; a completion returns to region zero. -/
@[expose] def ending {w : World} (exit : Except Val Flow) (id : Nat) (t : State w) : Res w Flow :=
  match exit with
  | .ok f => .ok f { t with region := 0 }
  | .error v => .throw v { t with region := id+1 }

/-- What one statement does from every state, of any world, that agrees with
the probe state `s` at `needs`, whatever values `s` has symbols for there. It
writes and allocates exactly `edits` with those values, ends as `exit` says,
and exhausts exactly the fuel bounds below `threshold`. The host must give the
answers listed in `needs`. A statement that could consult the host in any
other way, or inspect a symbol, has no summary. -/
structure Summary (s : State World.probe) (u : LinkedUnit) where
  needs : List Point
  edits : List Edit
  exit : Except Val Flow
  threshold : Nat
  runs : ∀ w σ (t : State w), Agree σ needs s t → FitsAll (fillAll σ edits) t ∧ (Answered needs t → ∀ fuel,
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) t =
      if fuel < threshold then .fuel else ending exit u.id (runAll (fillAll σ edits) t))

theorem Summary.fits (x : Summary s u) : FitsAll x.edits s := by
  have := (x.runs _ Val.host s (.refl _ _)).1
  rwa [fillAll_same] at this

@[expose] def Summary.throws (x : Summary s u) : Bool := x.exit matches .error _

theorem Summary.runUnits (x : Summary s u) (normal : x.throws = false) {w : World} {σ : Valuation}
    {t : State w} (agree : Agree σ x.needs s t) (host : Answered x.needs t) (us : List LinkedUnit) (fuel : Nat) :
    Machine.runUnits fuel (u :: us) t =
      if fuel < x.threshold then .fuel else Machine.runUnits fuel us { runAll (fillAll σ x.edits) t with region := 0 } := by
  have step := (x.runs w σ t agree).2 host fuel
  obtain ⟨id, stmt, env⟩ := u
  change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel us) t = _
  change CoreJS.inRegion id (Machine.execStmt fuel env stmt) t = _ at step
  by_cases short : fuel < x.threshold
  · simp only [M.bind_apply, step, short, ↓reduceIte]
  · cases h : x.exit with
    | ok f => simp only [M.bind_apply, step, short, ↓reduceIte, h, ending]
    | error v => simp [Summary.throws, h] at normal

/-! ## Finding a summary -/

/-- Work allowed for one evaluation beyond its fuel, across all nested
activations. Fuel alone bounds a statement that makes no call. -/
private def work := 5000

private def active (s : State World.probe) (u : LinkedUnit) : State World.probe := { s with region := u.id+1 }

private def attempt? (answers : Answers) (s : State World.probe) (u : LinkedUnit) (fuel : Nat) :
    Option (Symbolic (active s u) (fun w _ => (Machine.execStmt fuel u.env u.stmt : M w Flow))) :=
  (statement? answers fuel u.env u.stmt (active s u)).run' (work + fuel)

/-- Bisect between a bound that exhausts and one that does not. This only
proposes a boundary; `summaryAt?` checks both sides of it. -/
private def boundary (exhausts : Nat → Bool) : Nat → Nat → Nat → Nat
  | 0, low, _ => low
  | n+1, low, high =>
    if high ≤ low+1 then low
    else
      let mid := (low+high)/2
      if exhausts mid then boundary exhausts n mid high else boundary exhausts n low mid

/-- Enough steps for most statements. One that finishes earlier takes no
longer for it. -/
private def limit := 65536

/-- The most steps for a long literal. `run?` nests once per step, and four
million steps overflowed the stack. -/
private def longest := 1048576

/-- How many parts a literal has, at any depth. Only needs to grow with the
data; other expressions count as one. -/
private partial def size : Expr → Nat
  | .arr es | .prim _ es => es.foldl (· + size ·) 1
  | .obj ps => ps.foldl (fun n p => n + match p with | .init k v => size k + size v | _ => 1) 1
  | .unary _ e | .spreadArg e => size e + 1
  | .binary _ a b => size a + size b + 1
  | _ => 1

private def parts (u : LinkedUnit) : Nat :=
  match u.stmt with
  | .decl _ _ e | .expr (.assign _ e) | .expr e => size e
  | _ => 0

/-- The number of steps to the end. A literal too long for `limit` gets a
bound for its size: an array element takes four steps and a field six. Other
statements that reach `limit` probably never end. -/
private def steps? (answers : Answers) (s : State World.probe) (u : LinkedUnit) : Option Nat :=
  within limit <|> do
    guard (limit < 8 * parts u)
    within (min longest (8 * parts u))
where
  within (most : Nat) : Option Nat := do
    let (ran, left) ← (statement? answers most u.env u.stmt (active s u)).run (work + most)
    if ran.outcome matches .fuel then none else return work + most - left

/-- Whether a literal has no summary because it needs more than `longest`
steps. This repeats the evaluation, so use it only to explain a refusal. -/
def tooLarge (s : State World.probe) (u : LinkedUnit) : Bool :=
  longest < 8 * parts u &&
    (attempt? (fun _ => none) s u longest).any (·.outcome matches .fuel)

private theorem in_region {w : World} {m : M w Flow} (id : Nat) (t : State w) :
    CoreJS.inRegion id m t = match m { t with region := id+1 } with
      | .ok f u => .ok f { u with region := 0 }
      | r => r := by
  rw [inRegion_result]
  cases m { t with region := id+1 } <;> rfl

private theorem at_boundary {α : Type} {w : World} {run : Nat → Res w α} {k : Nat} {r : Res w α}
    (more : ∀ {i j}, i ≤ j → (run i).le (run j)) (short : run k = .fuel) (done : run (k+1) = r)
    (finished : r ≠ .fuel) (fuel : Nat) : run fuel = if fuel < k+1 then .fuel else r := by
  split
  · exact (more (i := fuel) (j := k) (by omega)).elim id (·.trans short)
  · rcases more (i := k+1) (j := fuel) (by omega) with h | h
    · exact (finished (done.symm.trans h)).elim
    · exact h.symm.trans done

/-- The summary, if `k` is the last bound that exhausts. -/
private def summaryAt? (answers : Answers) (s : State World.probe) (u : LinkedUnit) (k : Nat) : Option (Summary s u) := do
  let short ← attempt? answers s u k
  guard (short.outcome matches .fuel)
  let done ← attempt? answers s u (k+1)
  let ⟨exit, ended⟩ : { e : Except Val Flow // done.outcome = (match e with | .ok f => .ok f | .error v => .throw v) } ←
    match h : done.outcome with
    | .ok f => some ⟨.ok f, h⟩
    | .throw v => some ⟨.error v, h⟩
    | .fuel => none
  match low : short.outcome with
  | .fuel =>
    return ⟨merge short.reads done.reads, done.edits, exit, k+1, by
      intro w σ t agree
      have sub {ps} (h : ∀ p ∈ ps, p ∈ merge short.reads done.reads) :
          Agree σ ps (active s u) { t with region := u.id+1 } :=
        (agree_setRegion _ _).mpr (agree.mono h)
      have first := short.runs w σ { t with region := u.id+1 } rfl (sub fun p mem => mem_merge.mpr (.inl mem))
      have second := done.runs w σ { t with region := u.id+1 } rfl (sub fun p mem => mem_merge.mpr (.inr mem))
      refine ⟨(fitsAll_setRegion _).mp second.1, fun host => at_boundary (fun le => Suspending.unitStep_le le _ _ _ _) ?_ ?_ ?_⟩
      · rw [in_region, first.2 (host.mono fun p mem => mem_merge.mpr (.inl mem)), low]; rfl
      · rw [in_region, second.2 (host.mono fun p mem => mem_merge.mpr (.inr mem)), ended, runAll_setRegion]
        cases exit <;> rfl
      · cases exit <;> simp [ending]⟩
  | _ => none

/-- A point in the realm's own region. The program allocates in the regions of
its statements, so region 0 holds only what the host made. -/
@[expose] def Point.realm : Point → Bool
  | .binding a | .slot a | .object a => a.region == 0
  | .bindingCount r | .objectCount r => r == 0
  | .answer .. => false

private def ofSteps? (answers : Answers) (s : State World.probe) (u : LinkedUnit) : Option (Summary s u) := do
  let steps ← steps? answers s u
  -- Without a nested call the bound is the number of steps taken. A nested
  -- call gets the fuel its caller has left, so the bound is smaller.
  if let some x := summaryAt? answers s u steps then return x
  summaryAt? answers s u (boundary (fun n => (attempt? answers s u n).any (·.outcome matches .fuel)) 16 0 steps)

/-- Follow a statement from `s` and keep what it reads and writes. `s` need
not be the state it later runs from: only `needs` has to agree there, and the
host has to give the answers used.

The model starts with an unchanged realm, but a page can change the realm's
objects before the program runs. No promise fixes one of them as a whole, so a
statement that needs one has no summary. What remains agrees with a start in
any realm. -/
def summary? (answers : Answers) (s : State World.probe) (u : LinkedUnit) : Option (Summary s u) := do
  let x ← ofSteps? answers s u
  guard (!x.needs.any (·.realm))
  return x

end Debundle.Checker.Footprint
end

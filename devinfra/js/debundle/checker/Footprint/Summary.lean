module

public import Checker.Footprint.Interpreter

public section

/-! One proved footprint per linked statement. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine HostFree

variable {s : Probe} {a b u : LinkedUnit}

/-- How a statement ends, with the region it leaves current. A throw keeps
the statement's own region; a completion returns to region zero. -/
@[expose] def ending {w : World} (exit : Except Val Flow) (id : Nat) (t : State w) : Res w Flow :=
  match exit with
  | .ok f => .ok f { t with region := 0 }
  | .error v => .throw v { t with region := id+1 }

/-- What one statement does from every state, of any world, that agrees with
the probe state `s` at `needs`, whatever values `s` has symbols for there. It
writes and allocates exactly `edits` with those values and ends as `exit` says
once the step bound is large enough. The host must give the
answers listed in `needs`. A statement that could consult the host in any
other way, or inspect a symbol, has no summary. -/
structure Summary (s : Probe) (u : LinkedUnit) where
  needs : List Point
  edits : List Edit
  exit : Except Val Flow
  runs : ∀ w σ (t : State w), Agree σ needs s.state t → FitsAll (fillAll σ edits) t ∧ (Answered needs t → ∃ fuel,
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) t = ending exit u.id (runAll (fillAll σ edits) t))

theorem Summary.fits (x : Summary s u) : FitsAll x.edits s.state := by
  have := (x.runs _ Valuation.identity s.state (.refl _ _)).1
  rwa [fillAll_same] at this

@[expose] def Summary.throws (x : Summary s u) : Bool := x.exit matches .error _

/-! ## Finding a summary -/

/-- Work allowed for one evaluation beyond its fuel, across all nested
activations. Fuel alone bounds a statement that makes no call. -/
private def work := 5000

private def active (s : Probe) (u : LinkedUnit) : Probe := s.enter (u.id+1)

private def attempt? (answers : Answers) (s : Probe) (u : LinkedUnit) (fuel : Nat) :
    Option (Symbolic (active s u) (fun w _ => (Machine.execStmt fuel u.env u.stmt : M w Flow))) :=
  (statement? answers fuel u.env u.stmt (active s u)).run' (work + fuel)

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

/-- Run a statement to its end. A literal too long for `limit` gets a bound
for its size: an array element takes four steps and a field six. Other
statements that reach `limit` probably never end. -/
private def run? (answers : Answers) (s : Probe) (u : LinkedUnit) :
    Option ((fuel : Nat) × Symbolic (active s u) (fun w _ => (Machine.execStmt fuel u.env u.stmt : M w Flow))) :=
  within limit <|> do
    guard (limit < 8 * parts u)
    within (min longest (8 * parts u))
where
  within (most : Nat) := do
    let ran ← attempt? answers s u most
    if ran.outcome matches .fuel then none else return ⟨most, ran⟩

private theorem in_region {w : World} {m : M w Flow} (id : Nat) (t : State w) :
    CoreJS.inRegion id m t = match m { t with region := id+1 } with
      | .ok f u => .ok f { u with region := 0 }
      | r => r := by
  rw [inRegion_result]
  cases m { t with region := id+1 } <;> rfl

/-- Follow a statement from `s` and keep what it reads and writes. `s` need
not be the state it later runs from: only `needs` has to agree there, and the
host has to give the answers used. -/
def summary? (answers : Answers) (s : Probe) (u : LinkedUnit) : Option (Summary s u) := do
  let ⟨fuel, ran⟩ ← run? answers s u
  let ⟨exit, ended⟩ : { e : Except Val Flow // ran.outcome = (match e with | .ok f => .ok f | .error v => .throw v) } ←
    match h : ran.outcome with
    | .ok f => some ⟨.ok f, h⟩
    | .throw v => some ⟨.error v, h⟩
    | .fuel => none
  return ⟨ran.reads, ran.edits, exit, by
    intro w σ t agree
    have done := ran.runs w σ { t with region := u.id+1 } rfl ((agree_setRegion _ _).mpr agree)
    refine ⟨(fitsAll_setRegion _).mp done.1, fun host => ⟨fuel, ?_⟩⟩
    rw [in_region, done.2 host, ended, runAll_setRegion]
    cases exit <;> rfl⟩

end Debundle.Checker.Footprint
end

module

public import Operations.Machine.Outer.Ordered

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {a : Pending} {t : State w}

def Split.record (id : Nat) (rest : List LinkedUnit) : Split w → List (Pending × State w)
  | .over _ => []
  | .atCall site spare s => [(⟨id, site, spare, rest⟩, s)]

/-- Record the request before resuming the frames. A throw or stop in
the handler still counts. An operand that fails before dispatch does not. -/
def requestsFrom (dispatch : Nat → Call w) (fuel : Nat) :
    List LinkedUnit → State w → List (Pending × State w)
  | [], _ => []
  | (id, stmt, env) :: rest, s =>
    let split := inspectStmt fuel env stmt {s with region := id + 1}
    split.record id rest ++ match split.run dispatch with
      | .ok _ next => requestsFrom dispatch fuel rest {next with region := 0}
      | _ => []

private theorem mem_record (split : Split w) (id : Nat) (rest : List LinkedUnit) :
    (a, t) ∈ split.record id rest ↔
      id = a.id ∧ rest = a.rest ∧ split = .atCall a.site a.spare t := by
  cases split <;> cases a <;> simp [Split.record, eq_comm, and_assoc, and_comm, and_left_comm]

variable (dispatch : Nat → Call w) (fuel : Nat)

private theorem mem_cons (id : Nat) (stmt : Stmt) (env : Env) (rest : List LinkedUnit) (s : State w) :
    (a, t) ∈ requestsFrom dispatch fuel ((id, stmt, env) :: rest) s ↔
      (id = a.id ∧ rest = a.rest ∧
        inspectStmt fuel env stmt {s with region := id + 1} = .atCall a.site a.spare t) ∨
      ∃ next, run dispatch fuel [(id, stmt, env)] s = .ok () next ∧
        (a, t) ∈ requestsFrom dispatch fuel rest next := by
  rw [requestsFrom, List.mem_append, mem_record]
  apply or_congr Iff.rfl
  rw [run, M.bind_apply, inRegion_result]
  unfold exec
  have returned (z : State w) : (pure () : M w Unit) z = .ok () z := rfl
  cases (inspectStmt fuel env stmt {s with region := id + 1}).run dispatch <;> simp [run, returned]

private theorem mem_from (units : List LinkedUnit) (start : State w) :
    (a, t) ∈ requestsFrom dispatch fuel units start ↔
      ∃ pre stmt env s, units = pre ++ (a.id, stmt, env) :: a.rest ∧
        run dispatch fuel pre start = .ok () s ∧
        inspectStmt fuel env stmt {s with region := a.id + 1} = .atCall a.site a.spare t := by
  induction units generalizing start with
  | nil => simp [requestsFrom]
  | cons row rest ih =>
    obtain ⟨id, stmt, env⟩ := row
    rw [mem_cons]
    constructor
    · rintro (⟨rfl, rfl, found⟩ | ⟨next, ran, later⟩)
      · exact ⟨[], stmt, env, start, rfl, rfl, found⟩
      obtain ⟨pre, st, scope, s, rows, reached, found⟩ := (ih next).mp later
      refine ⟨[(id, stmt, env)] ++ pre, st, scope, s, by simp [rows], ?_, found⟩
      rw [append, M.bind_apply, ran]
      exact reached
    · rintro ⟨pre, st, scope, s, rows, reached, found⟩
      cases pre with
      | nil =>
        simp only [List.nil_append, List.cons.injEq, Prod.mk.injEq] at rows
        obtain ⟨⟨rfl, rfl, rfl⟩, rfl⟩ := rows
        cases reached
        exact .inl ⟨rfl, rfl, found⟩
      | cons u pre =>
        obtain ⟨rfl, tail⟩ := List.cons.inj rows
        change run dispatch fuel ([_] ++ pre) start = _ at reached
        rw [append] at reached
        obtain ⟨_, next, ran, later⟩ := bind_ok reached
        exact .inr ⟨next, ran, (ih next).mpr ⟨pre, st, scope, s, tail, later, found⟩⟩

/-- The two smallest bounds use the unfiltered rows and cannot reach a
hook. Larger bounds inspect the captured schedule in execution order. -/
def requests (l : CheckedLink p w d) : List (Pending × State w) :=
  if fuel < 2 then [] else requestsFrom dispatch fuel (executableUnits l) l.ready

theorem mem_requests (l : CheckedLink p w d) :
    (a, t) ∈ requests dispatch fuel l ↔ Hit dispatch fuel l a t := by
  unfold requests Hit
  split
  · simp [show ¬ 2 ≤ fuel by omega]
  · rw [mem_from, and_iff_right (by omega)]

theorem requests_ordered (links : OrderedLinks p q) (l : CheckedLink p w d) (r : CheckedLink q w d) :
    requests dispatch fuel l = requests dispatch fuel r := by
  obtain ⟨rows, state⟩ := aligned links l r
  rw [requests, requests, rows, state]

end EsmSplit.Approaches.Operations.MachineOuter

end

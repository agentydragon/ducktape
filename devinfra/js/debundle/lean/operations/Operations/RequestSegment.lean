module

public import Operations.Machine.CallBoundary
public import Operations.Machine.Outer.Basic
public import EsmSplit.CoreJS.Observation.InteractivePath

@[expose] public section

namespace EsmSplit.Approaches.Operations.RequestSegment

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine
open EsmSplit.Approaches.Operations.MachineCallBoundary

abbrev Cut {w : World} (fuel : Nat) := CoreJS.InteractivePath.Schedule.PlanCut (Machine.runUnits (W := w) fuel)
abbrev View {w : World} (fuel : Nat) := CoreJS.InteractivePath.Schedule.SegmentExit (Machine.runUnits (W := w) fuel)

open MachineOuter (Use)

inductive Operation where
  | call (callee : Val) (args : List Val)
  | read (receiver : Val) (key : String)

structure Target (w : World) where
  op : Operation
  use : Use
  budget : Nat -- after dispatch
  state : State w

def Target.config (a : Target w) : Config :=
  match a.op with
  | .call f vs => (.ret (.vals vs), [.callArgs f .undef, a.use.frame])
  | .read v k => (.ret (.val (.str (.text k))), [.getKey v, a.use.frame])

def Target.dispatch (a : Target w) : M w Val :=
  match a.op with
  | .call f vs => Machine.call a.budget f .undef vs
  | .read v k => getProp (Machine.call a.budget) v (.str (.text k))

def Target.event (a : Target w) : CoreJS.InteractivePath.Event :=
  match a.op with
  | .call f vs => .call f .undef vs
  | .read v k => .get v (.str k)

abbrev Hit (a : Target w) := StepsTo (a.budget+1) a.config a.state

def recognize : (fuel : Nat) → (c : Config) → (s : State w) → Option {a : Target w // Hit a fuel c s}
  | n+1, (.ret (.val (.str (.text k))), [.getKey v, .declStmt e .const x]), s =>
    some ⟨⟨.read v k, .bindResult e x, n, s⟩, .here⟩
  | n+1, (.ret (.val (.str (.text k))), [.getKey v, .exprStmt]), s =>
    some ⟨⟨.read v k, .discard, n, s⟩, .here⟩
  | n+1, c, s => do
    let ⟨a, eq⟩ ← MachineOuter.boundary c
    return ⟨⟨.call a.callee a.args, a.use, n, s⟩, eq ▸ .here⟩
  | 0, _, _ => none

theorem Target.initializer {a : Target w} {fuel env stmt} {s : State w}
    (hit : Hit a fuel (.stmt env stmt, []) s) :
    Machine.execStmt fuel env stmt s = a.use.resume a.budget a.dispatch a.state := by
  change (Machine.run fuel (.stmt env stmt, []) s).bindM _ = _
  rw [StepsTo.run hit]
  obtain ⟨op, use, n, t⟩ := a
  cases op with
  | read v k => rfl
  | call f vs => cases vs with
    | nil => rfl
    | cons v vs => cases vs <;> rfl

def supported : Stmt → Bool
  | .decl .const _ rhs | .expr rhs => (rhs matches .call _ _ | .get _ (.str (.text _)))
  | _ => false

/-- Stop at the selected statement, without interpreting any suffix after a failed lookup. -/
def inspect (fuel : Nat) (rows : List LinkedUnit) (s : State w) (skip : Nat) :
    Except String (View fuel rows s) := do
  let pre := rows.take skip
  match shape : rows.drop skip with
  | (id, stmt, env) :: rest =>
    unless supported stmt do throw "unsupported interaction site"
    have split := (List.take_append_drop skip rows).symm.trans (congrArg (pre ++ ·) shape)
    have prefixRun : Machine.runUnits fuel rows s = (Machine.runUnits fuel pre s).bindM
        (fun _ => Machine.runUnits fuel ((id, stmt, env) :: rest)) := by
      rw [split, MachineExchange.append, M.bind_result]
    match ran : Machine.runUnits fuel pre s with
    | .ok () prior =>
      let entered := {prior with region := id+1}
      have unit : Machine.runUnits fuel rows s = (Machine.execStmt fuel env stmt entered).bindM
          (fun _ t => Machine.runUnits fuel rest {t with region := 0}) := by
        rw [prefixRun, ran]
        simp only [Res.bindM, Machine.runUnits, inRegion_result, M.bind_apply]
        cases Machine.execStmt fuel env stmt entered <;> rfl
      match searchWith recognize fuel (.stmt env stmt, []) entered with
      | .found ⟨a, hit⟩ =>
        let resume := fun reply => a.use.resume a.budget reply >>= fun _ =>
          modifyState fun t => {t with region := 0}
        return .ask ⟨a.event, a.state, a.dispatch, rest, resume, by
          rw [unit, a.initializer hit]
          simp only [resume, M.bind_apply, modifyState]
          cases a.use.resume a.budget a.dispatch a.state <;> rfl⟩
      | .ended why result stopped =>
        have exec : Machine.execStmt fuel env stmt entered = result.bindM (fun r => r.flow?) := by
          rw [Machine.execStmt, M.bind_result, stopped]
        match actual : result with
        | .ok _ _ => throw why
        | .throw v t => return .ended (.throw v t) (by rw [unit, exec, actual]; rfl)
        | .unknown why t => return .ended (.unknown why t) (by rw [unit, exec, actual]; rfl)
        | .fuel => return .ended .fuel (by rw [unit, exec, actual]; rfl)
        | .violated p => return .ended (.violated p) (by rw [unit, exec, actual]; rfl)
    | .throw v t => return .ended (.throw v t) (by rw [prefixRun, ran]; rfl)
    | .unknown why t => return .ended (.unknown why t) (by rw [prefixRun, ran]; rfl)
    | .fuel => return .ended .fuel (by rw [prefixRun, ran]; rfl)
    | .violated p => return .ended (.violated p) (by rw [prefixRun, ran]; rfl)
  | _ => throw "missing or unsupported interaction site"

end EsmSplit.Approaches.Operations.RequestSegment

end

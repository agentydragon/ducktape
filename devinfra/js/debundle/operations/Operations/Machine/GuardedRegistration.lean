module

public import Operations.Machine.Exchange
public import Operations.Machine.ReplyPrefix
public import Operations.Machine.RetainedReply

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineGuardedRegistration

open CoreJS CoreJS.LinkedBehavior

variable {p q : Program} {w : World} {d : Display} {n : Nat}

/-- The guard throws in the actual post-assignment state. Neither program
can run the registration or drain jobs after that throw. -/
theorem ends (first : MachineReplyPrefix.Step p q w d n)
    {guard second : LinkedUnit} {rest : List LinkedUnit} {next final : State w} {answer : Val}
    (shape : first.source.cut.rest = guard :: second :: rest)
    (reply : first.source.cut.production = .ok answer next)
    (denied : Machine.runUnits (n+15) [guard] (first.source.cut.after answer next) =
      .throw (.str "denied") final) :
    Machine.runProgram w d (n+15) p = .throw (.str "denied") final ∧
    Machine.runProgram w d (n+15) q = .throw (.str "denied") final := by
  obtain ⟨left, right⟩ := first.runs reply
  rw [left, right, MachineSites.Cut.resume, shape]
  rw [show guard :: second :: rest = [guard] ++ second :: rest from rfl,
    MachineExchange.append, M.bind_apply, denied]
  exact ⟨rfl, rfl⟩

/-- Both programs reach the same question. A grant must cross one guard
and reach a shared callback handoff with a continuation for every reply.
A denial must throw at that guard in the very state where both runs end. -/
def Branch (p q : Program) (w : World) [DecidableEq w.σ] (d : Display) (n : Nat) (allow : Bool) : Prop :=
  ∃ (first : MachineReplyPrefix.Step p q w d n) (guard second : LinkedUnit)
      (rest : List LinkedUnit) (next : State w),
    first.source.cut.callee = .host "ask" ∧ first.source.cut.argument = .bool true ∧
    first.source.cut.rest = guard :: second :: rest ∧
    first.source.cut.production = .ok (.bool allow) next ∧
    let start := first.source.cut.after (.bool allow) next
    if allow then
      ∃ (mid : State w) (reg : MachineReplyPrefix.Step p q w d n) (a : Addr) (o : Obj) (final : State w),
        Machine.runUnits (n+15) [guard] start = .ok () mid ∧
        first.next 1 = .ok reg ∧
        reg.source.cut.callee = .host "register" ∧ reg.source.cut.argument = .obj a ∧
        Nonempty (MachineDirectCall.Retained p q d reg.source.cut "register" a o) ∧
        Machine.runProgram w d (n+15) p = .ok () final ∧ Machine.runProgram w d (n+15) q = .ok () final
    else
      ∃ final, Machine.runUnits (n+15) [guard] start = .throw (.str "denied") final ∧
        Machine.runProgram w d (n+15) p = .throw (.str "denied") final ∧
        Machine.runProgram w d (n+15) q = .throw (.str "denied") final

def checkBranch (pair : CheckedProbePair p q) (exchanged : List Nat)
    (w : World) [DecidableEq w.σ] (d : Display) (n count : Nat) (allow : Bool) :
    Except String (PLift (Branch p q w d n allow)) := do
  let before := OrderedMachine.active pair.before
  let after := OrderedMachine.active pair.after
  let some question := before[count]? | throw "missing question"
  if question.id ∈ exchanged then throw "question within exchange"
  let some ⟨same⟩ := MachineExchange.checkStatic? (before.take count) (after.take count)
    | throw "unproved machine prefix"
  let (left, right) ← MachineDirectCall.cursorsAfter pair w d n count same
  let first ← MachineReplyPrefix.pairSteps left right
  let ⟨ask⟩ ← first.source.cut.expect (.host "ask") (.bool true)
  match shape : first.source.cut.rest with
  | guard :: second :: rest =>
    match answer : first.source.cut.production with
    | .ok (.bool value) next =>
      let .isTrue answers := (inferInstance : Decidable (value = allow)) | throw "unexpected earlier reply"
      have reply : first.source.cut.production = .ok (.bool allow) next := by rw [← answers]; exact answer
      let start := first.source.cut.after (.bool allow) next
      if granted : allow = true then
        if second.id ∈ exchanged then throw "registration within exchange"
        match guardRun : Machine.runUnits (n+15) [guard] start with
        | .ok () mid =>
          match advanced : first.next 1 with
          | .error why => throw why
          | .ok reg =>
            let c := reg.source.cut
            have source : MachineDirectCall.Reached p d c := ⟨c.rest, reg.source.reached, fun _ => rfl⟩
            let ⟨a, o, retained⟩ ← MachineDirectCall.checkRetained source reg.shared "register"
            let ⟨request⟩ ← c.expect (.host "register") (.obj a)
            match done : MachineSites.checkpoint (n+15) (c.resume c.production) with
            | .ok () final =>
              return ⟨by
                refine ⟨first, guard, second, rest, next, ask.1, ask.2, shape, reply, ?_⟩
                dsimp only
                rw [ite_eq_left granted]
                obtain ⟨src, dst⟩ := reg.runs rfl
                exact ⟨mid, reg, a, o, final, guardRun, advanced, request.1, request.2, ⟨retained⟩,
                  src.trans done, dst.trans done⟩⟩
            | _ => throw "registration did not complete"
        | _ => throw "grant did not reach registration"
      else
        match guardRun : Machine.runUnits (n+15) [guard] start with
        | .throw (.str "denied") final =>
          return ⟨by
            refine ⟨first, guard, second, rest, next, ask.1, ask.2, shape, reply, ?_⟩
            dsimp only
            rw [ite_eq_right granted]
            exact ⟨final, guardRun, ends first shape reply guardRun⟩⟩
        | _ => throw "denial did not throw before registration"
    | _ => throw "earlier call did not return a Boolean"
  | _ => throw "missing two-call sequence"

end EsmSplit.Approaches.Operations.MachineGuardedRegistration

end

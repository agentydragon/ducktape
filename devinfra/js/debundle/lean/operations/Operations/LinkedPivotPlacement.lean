module

public import Operations.Machine.MixedReads
public import Operations.Machine.BaseClass
public import Operations.Machine.Object
public import Operations.Machine.Schedule
public import EsmSplit.CoreJS.ExchangeScript

public section

namespace EsmSplit.Approaches.Operations.LinkedPivotPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Use the reached budget for the supported declaration kind. Static
initializers run during class allocation, so check their operands too. -/
def allocation? (s : State World.probe) (id : Nat) (env : Env) (name : Name) :
    (kind : DeclKind) → (e : Expr) → Option {_b : MachineDeclaration.Budget s (id, .decl kind name e, env) //
      ∀ w, MachineRegion.Operand w (id+1) (fun _ => False) env e}
  | .const, .regexp data => do
    let budget ← MachineDeclaration.literalObject? s (id, .decl .const name (.regexp data), env)
    return ⟨budget, fun _ => MachineRegion.Operand.regexp data⟩
  | .const, .obj ps => MachineObject.budget? s id .const name ps env
  | .let_, .cls label self ctor ms => do
    if safe : literalClassMembers ms = true ∧ ms.all MachineRegion.simpleStatic = true then
      let budget ← MachineDeclaration.baseClass? s (id, .decl .let_ name (.cls label self ctor ms), env)
      return ⟨budget, fun _ => MachineRegion.Operand.baseClass label self ctor safe.1 safe.2⟩
    else none
  | _, _ => none

/-- Recognize the two costed shapes and read the captured address once. -/
private def reader? : (u : LinkedUnit) → Option {c : Addr // MachineMixedReads.Reads c u}
  | (id, .expr (.var x), env) => do
    let ⟨c, bound⟩ ← (env.vars.lookup x).attach
    return ⟨c, .bare id x env bound⟩
  | (id, .expr (.seq (.num k) (.var x)), env) => do
    let ⟨c, bound⟩ ← (env.vars.lookup x).attach
    return ⟨c, .padded id k x env bound⟩
  | _ => none

/-- Resolve every discarded read against the same installed cell. -/
def readers? (c : Addr) : (rs : List LinkedUnit) →
    Option (PLift (∀ u ∈ rs, MachineMixedReads.Reads c u))
  | [] => some ⟨by simp⟩
  | u :: us => do
    let ⟨a, row⟩ ← reader? u
    if same : a = c then
      let ⟨rest⟩ ← readers? c us
      return ⟨fun v h => (List.mem_cons.mp h).elim (fun eq => eq.symm ▸ same ▸ row) (rest v)⟩
    else none

private def step? (ready : State World.probe) (pre : List LinkedUnit) :
    (head : LinkedUnit) → (rest : List LinkedUnit) → (pivot : LinkedUnit) → (tail : List LinkedUnit) →
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) ready
      (pre ++ (head :: rest) ++ pivot :: tail) (pre ++ pivot :: ((head :: rest) ++ tail))))
  | first, rest, (id, .decl kind name e, env), tail => do
    let pivot : LinkedUnit := (id, .decl kind name e, env)
    if owned : localPivotOk pivot then
      let ⟨c, row⟩ ← reader? first
      if away : c.region ≠ id+1 then
        let ⟨peers⟩ ← readers? c rest
        let prefixBudget ← MachinePrefix.prefixBudget? ready pre false
        match live : prefixBudget.next.cellAt c with
        | some ⟨some _, _⟩ =>
          let ⟨budget, operand⟩ ← allocation? prefixBudget.next id env name kind e
          return ⟨fun w _ d n => by
            apply MachineMixedReads.crossLocal (n+2) pre tail row peers
              (reached := linkState w d prefixBudget.next)
            · intro mid run
              rw [prefixBudget.run _ _ trivial] at run
              split at run <;> cases run
              rfl
            · exact ⟨_, _, live⟩
            · exact away
            · exact MachineRegion.declaration (operand w) (localPivotOk_decl owned).2.1 kind (n+2)
            · intro _
              have ran := budget.run (n+2) w trivial d
              split at ran
              · exact Or.inl ran
              · exact Or.inr ⟨_, _, ran⟩⟩
        | _ => none
      else none
    else none
  | _, _, _, _ => none

/-- Replay one contiguous leftward insertion from the saved script. The result concerns the actual
target only after checking its order, statements and lexical captures. -/
def compare? (ready : State World.probe) (us vs : List LinkedUnit) (script : Option (List Nat)) :
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) ready us vs)) := do
  let some (i :: steps) := script | none
  let start := i - steps.length
  guard ((List.range (steps.length+1)).reverse.map (start+·) == i :: steps)
  let ⟨before, lastRead, pivot, tail, cut⟩ ← ExchangeScript.position? us i
  let pre := before.take start
  let crossed := before.drop start ++ [lastRead]
  match found : crossed with
  | [] => none
  | head :: rs => do
    let ⟨swap⟩ ← step? ready pre head rs pivot tail
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered (pre ++ pivot :: ((head :: rs) ++ tail)) vs).toOption
    have source : us = pre ++ (head :: rs) ++ pivot :: tail := by
      rw [← found, cut]
      change before ++ lastRead :: pivot :: tail =
        (before.take start ++ (before.drop start ++ [lastRead])) ++ pivot :: tail
      rw [← List.append_assoc, List.take_append_drop, List.append_assoc]
      simp only [List.cons_append, List.nil_append]
    return ⟨fun w hw d n => by
      rw [source]
      exact (swap w hw d n).trans (congrFun (ordered.runs w n) _)⟩

end EsmSplit.Approaches.Operations.LinkedPivotPlacement

end

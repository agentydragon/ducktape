module

public import Operations.LinkedPivotPlacement
public import EsmSplit.CoreJS.CellAssignment

public section

namespace EsmSplit.Approaches.Operations.MixedSeedPivot

open CoreJS CoreJS.LinkedBehavior
abbrev reached (s : State World.probe) (c : Addr) (v : Float) : State World.probe :=
  {s.assign c (.num v) with region := 0}

/-- Retain the resolution of every read, the hoisted isolation window, and the
budget of the allocating declaration at the state reached by the numeric write. -/
inductive Rows (s : State World.probe) : List LinkedUnit → List LinkedUnit → Prop where
  | swap {seed id : Nat} {writer env : Env} {x name : Name} {v : Float} {kind : DeclKind} {e : Expr}
      {c : Addr} {b : Binding} {first : LinkedUnit} {rest vs : List LinkedUnit}
      (write : writer.vars.lookup x = some c) (cell : s.cellAt c = some b)
      (reads : ∀ u ∈ first :: rest, MachineMixedReads.Reads c u)
      (away : c.region ≠ id+1)
      (owned : localPivotOk (id,.decl kind name e,env) = true)
      (frame : CheckedPivot s [(seed,.decl .const x (.num v),writer)] (first :: rest)
        (id,.decl kind name e,env))
      (budget : MachineDeclaration.Budget (reached s c v) (id,.decl kind name e,env))
      (operand : ∀ w, MachineRegion.Operand w (id+1) (fun _ => False) env e)
      (target : MachineExchange.Ordered
        ((seed,.decl .const x (.num v),writer) :: (id,.decl kind name e,env) :: first :: rest) vs) :
      Rows s ((seed,.decl .const x (.num v),writer) :: (first :: rest) ++ [(id,.decl kind name e,env)]) vs

private def insert? (s : State World.probe) (incoming : Thunk (Option (IncomingRegions s)))
    (seed : Nat) (x : Name) (v : Float) (writer : Env) (first : LinkedUnit) (rest : List LinkedUnit)
    (id : Nat) (kind : DeclKind) (name : Name) (e : Expr) (env : Env) (vs : List LinkedUnit) :
    Option (PLift (Rows s ((seed,.decl .const x (.num v),writer) :: (first :: rest) ++
      [(id,.decl kind name e,env)]) vs)) := do
    let a : LinkedUnit := (seed,.decl .const x (.num v),writer)
    let p : LinkedUnit := (id,.decl kind name e,env)
    let rs := first :: rest
    let ⟨c, write⟩ ← (writer.vars.lookup x).attach
    let ⟨_, cell⟩ ← (s.cellAt c).attach
    let ⟨reads⟩ ← LinkedPivotPlacement.readers? c rs
    if away : c.region ≠ id+1 then
      if owned : localPivotOk p then
        let ⟨frame⟩ ← (checkPivot s incoming [.ofUnit a] (PreparedUnit.ofUnits rs) p).toOption
        let ⟨budget, operand⟩ ← LinkedPivotPlacement.allocation? (reached s c v) id env name kind e
        let ⟨target⟩ ← (MachineExchange.checkOrdered (a :: p :: rs) vs).toOption
        return ⟨.swap write cell reads away owned
          (by
            change CheckedPivot s [a] rs p
            rw [← PreparedUnit.ofUnits_units rs]
            exact frame) budget operand target⟩
      else none
    else none

/-- A record moving from the end to just after the seed crosses all the
intervening reads. Check their linked cells and the entire insertion script. -/
private def recordWindow? (s : State World.probe) (incoming : Thunk (Option (IncomingRegions s)))
    (plan : List Nat) : (us vs : List LinkedUnit) → Option (PLift (Rows s us vs))
  | (seed,.decl .const x (.num v),writer) :: first :: tail, vs => do
    match h : tail.reverse with
    | (id,.decl .const name (.obj [.init (.str key) (.num k)]),env) :: rev => do
      let rest := rev.reverse
      guard (plan == (List.range (rest.length+1)).reverse.map (·+1))
      let pivot : LinkedUnit := (id,.decl .const name (.obj [.init (.str key) (.num k)]),env)
      have split : tail = rest ++ [pivot] := by simpa [rest, pivot] using congrArg List.reverse h
      let ⟨hit⟩ ← insert? s incoming seed x v writer first rest id .const name
        (.obj [.init (.str key) (.num k)]) env vs
      return ⟨by rw [split]; exact hit⟩
    | _ => none
  | _, _ => none

/-- Keep the script length tied to the full linked window; never treat a
partial insertion as the complete before/after schedule. -/
def rows? (s : State World.probe) (incoming : Thunk (Option (IncomingRegions s))) :
    List Nat → (us vs : List LinkedUnit) → Option (PLift (Rows s us vs))
  | [3,2,1], [(seed,.decl .const x (.num v),writer),first,middle,last,
      (id,.decl .const name (.regexp data),env)], vs =>
    insert? s incoming seed x v writer first [middle,last] id .const name (.regexp data) env vs
  | [2,1], [(seed,.decl .const x (.num v),writer),first,last,
      (id,.decl .const name (.regexp data),env)], vs =>
    insert? s incoming seed x v writer first [last] id .const name (.regexp data) env vs
  | [1], [(seed,.decl .const x (.num v),writer),(peer,.expr (.seq (.num k) (.var y)),reader),
      (id,.decl .const name (.regexp data),env)], vs =>
    insert? s incoming seed x v writer (peer,.expr (.seq (.num k) (.var y)),reader) [] id .const name (.regexp data) env vs
  | [1], [(seed,.decl .const x (.num v),writer),(peer,.expr (.var y),reader),
      (id,.decl .let_ name (.cls (.fixed label) false (.mk (.fixed ctor) .classCtor false [] [] none)
        [.field true (.str key) (.num k)]),env)], vs => do
    guard (name == label && ctor == label)
    insert? s incoming seed x v writer (peer,.expr (.var y),reader) [] id .let_ name
      (.cls (.fixed label) false (.mk (.fixed ctor) .classCtor false [] [] none) [.field true (.str key) (.num k)]) env vs
  | plan, us, vs => recordWindow? s incoming plan us vs

theorem Rows.machine (h : Rows s us vs) : MachineFamily.PrefixRuns (fun _ => True) s us vs := by
  cases h with
  | @swap seed id writer env x name v kind e c b first rest vs write cell reads away owned frame budget operand target =>
    intro w _ d n
    apply Eq.trans _ (congrFun (target.runs w n) _)
    let mid := linkState w d (reached s c v)
    conv => rhs; rw [← List.append_nil (first :: rest)]
    apply MachineMixedReads.crossLocal (R := fun _ => False) (n+2) [(seed,.decl .const x (.num v),writer)] []
      (reads first List.mem_cons_self) (fun u hu => reads u (List.mem_cons_of_mem _ hu)) (reached := mid)
    · intro t ran
      have put := SharedPrefix.literalWrite (s := linkState w d s) (id := seed) (kind := .const)
        (e := .num v) (by decide) write rfl n
      change ((CoreJS.inRegion seed (Machine.execStmt (n+2) writer (.decl .const x (.num v))) >>=
        fun _ => pure ()) (linkState w d s)) = .ok () t at ran
      rw [M.bind_apply, put] at ran
      by_cases low : n < 2 <;> simp only [low, ↓reduceIte] at ran <;> cases ran
      rfl
    · refine ⟨.num v, b.mutable, ?_⟩
      change (s.assign c (.num v)).cellAt c = _
      rw [State.cellAt_assign_self, cell]
      rfl
    · exact away
    · exact MachineRegion.declaration (operand w) (localPivotOk_decl owned).2.1 kind (n+2)
    · intro _
      have ran := budget.run (n+2) w trivial d
      split at ran
      · exact Or.inl ran
      · exact Or.inr ⟨_, _, ran⟩

end EsmSplit.Approaches.Operations.MixedSeedPivot
end

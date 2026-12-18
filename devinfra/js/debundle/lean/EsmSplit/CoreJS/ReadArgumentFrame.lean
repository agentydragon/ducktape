module

public import EsmSplit.CoreJS.ClassAliasWindow

@[expose] public section

/-! Check a concrete reached state in the field helper tests. The production
window proves the call frame for every state satisfying its invariant. -/

namespace CoreJS

/-- Certify a direct call at a reached state. The checked result covers every
fuel and outcome, including reentry through getters or host functions. An
operations schedule needs this premise at every reachable crossing state. -/
def checkReadArgumentAt? (s : State W) (r : Nat) (source : Addr) (env : Env) :
    (st : Stmt) → Option (PLift (∀ n,
      let step := execStmt n env st
      let A := fun node => readArgumentAllowed r source node = true
      FramesAt r (· = source) step s ∧ (step s).Accessible [] A (FlowSafe A)))
  | .expr (.call (.var fn) (.var x :: tail)) => do
    let site ← argumentSite? s r source env fn x tail
    return ⟨fun n => readArgumentCall_frame env fn x tail site.fnRead site.firstRead
      site.fnSafe site.firstSafe site.tailSafe ArgumentEnvelope.away (ArgumentEnvelope.fresh r source)
      (ArgumentEnvelope.intrinsic source site.region.1) site.access site.region.2 n⟩
  | _ => none

/-- Check the outer binding read by a following alias against the actual call
and scopes. Both orders of normal completion produce the same complete state. -/
def checkCallAliasAt? (s : State W) (call : LinkedUnit) : (alias : LinkedUnit) →
    Option (PLift (∀ n,
      CommuteOn (· = s) (unitStep n call) (unitStep n alias) ∧
      CommuteOn (· = s) (unitStep n alias) (unitStep n call)))
  | (id, .decl kind name (.var x), env) => do
    let a ← argumentAlias? (id + 1) env name x
    let ⟨frame⟩ ← checkReadArgumentAt? { s with region := call.id + 1 } (id + 1) a.source call.env call.stmt
    return ⟨by
      intro n
      have loc : Local (id + 1) (· = a.source) (execStmt n env (.decl kind name (.var x)) : M W Flow) := by
        apply decl_local (by rfl)
        · intro z hz c hc
          obtain rfl : z = x := by simpa [Expr.readsNow] using hz
          exact Or.inl (Option.some.inj (hc.symm.trans a.read))
        · intro c hc
          exact (congrArg Addr.region (Option.some.inj (hc.symm.trans a.write))).trans a.own
      have reached : ∀ t : State W, t = s →
          FramesAt (id + 1) (· = a.source) (execStmt n call.env call.stmt) { t with region := call.id + 1 } := by
        rintro _ rfl
        exact (frame n).1
      exact ⟨frame_local_units_commuteOn loc reached, local_frame_units_commuteOn loc reached⟩⟩
  | _ => none

end CoreJS

end

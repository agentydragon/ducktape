module

public import Operations.ReachedCallGuard
public import Operations.ScalarFramesAudit
import Operations.ConstantCallAudit
import EsmSplit.CoreJS.OrderedRun

@[expose] public section
namespace EsmSplit.Approaches.Operations.ReachedPeers

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier ReachedCallEffects

local instance : DecidableEq Access := fun ⟨a,b⟩ ⟨c,d⟩ =>
  decidable_of_iff (a = c ∧ b = d) (by simp)

private theorem reached {v : Res w Unit} {t u : State w} {short : Prop} [Decidable short]
    (step : v = if short then .fuel else .ok () t) (hit : v = .ok () u) : u = t := by
  rw [step] at hit
  split at hit <;> cases hit
  rfl

/-- Keep the original hoist in the plan. At low fuel it cannot produce a
successful step; otherwise filtering this single inert row leaves the root. -/
private theorem hoistStep (a : LinkedUnit) (idle : a.stmt.inert = true)
    (pureStart : OrderedMachine.pureStart [a] = true)
    {t : State w} (root : t.region = 0) (n : Nat) :
    (∀ u, runUnits n [a] t = .ok () u → u = t) ∧
    (∀ u, Machine.runUnits n [a] t = .ok () u → u = t) := by
  constructor
  · intro u hit
    cases n with
    | zero => contradiction
    | succ k =>
      rw [HoistedFunctionLink.runUnits_filter_inert k [a] t root] at hit
      simp only [List.filter_cons, idle, Bool.not_true, Bool.false_eq_true, ↓reduceIte, List.filter_nil] at hit
      change Res.ok () t = Res.ok () u at hit
      exact (Res.ok.inj hit).2.symm
  · intro u hit
    by_cases low : n < 2
    · rw [OrderedMachine.runUnits_lowFuel n low (fun _ => pureStart)] at hit
      contradiction
    · obtain ⟨k,rfl⟩ : ∃ k, n = k+2 := ⟨n-2, by omega⟩
      rw [OrderedMachine.filter_inert k [a] t root] at hit
      simp only [List.filter_cons, idle, Bool.not_true, Bool.false_eq_true, ↓reduceIte, List.filter_nil] at hit
      change Res.ok () t = Res.ok () u at hit
      exact (Res.ok.inj hit).2.symm

abbrev Engine (machine : Bool) (n : Nat) : List LinkedUnit → M w Unit :=
  if machine then Machine.runUnits n else runUnits n

abbrev Diamond (s : State World.probe) (u call : LinkedUnit) :=
  ∀ machine (w : World) d n, Engine machine n [u,call] (linkState w d s) =
    Engine machine n [call,u] (linkState w d s)

theorem swap {s : State World.probe} {u c : LinkedUnit}
    (law : ConstantCallPlacement.Runs s [c,u] [u,c])
    (a : OrderedMachine.pureStart [c,u] = true) (b : OrderedMachine.pureStart [u,c] = true) :
    Diamond s u c := by
  intro m w d n
  cases m
  · exact (law.exchange.runs w d n).symm
  · exact (ReachedCallCut.pair law a b (w := w) (d := d) rfl n).symm

/-- The checked call at one reached state. The peer must supply independence
before a crossing can use the pair equality. -/
structure Call (s : State World.probe) (call : LinkedUnit) where
  fx : Effect
  cross : ∀ {j env x e}, (p : MachineIntrinsicBudget.Capture [] s env x e .const) →
    Except String (PLift (Independent (peerEffects p) fx → Diamond s (peerRow j env x e) call))

def call? (s : State World.probe) : (u : LinkedUnit) → Option (Call s u)
  | (i,.decl .const x (.call (.var f) []),env) => do
    if let some wr := Writer.check? s i env f x then
      return ⟨wr.effects, fun {j _ _ rhs} p => do
        let some ⟨_,lit⟩ := rhs.literalValue?.attach | throw "writer needs a literal peer"
        let .isTrue empty := decEq p.source.cells [] | throw "literal reads a cell"
        return ⟨fun ind => swap (writer (j := j) wr p.bound lit (by simpa [peerEffects, empty] using ind)) rfl rfl⟩⟩
    else
      let c ← SharedPrefix.callee? s env f
      let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
      let .isFalse ne := decEq c.src dst | none
      return ⟨readerEffects c dst, fun {j _ _ _} p =>
        .ok ⟨fun ind => swap (reader (i := i) (j := j) c bound ne p ind) rfl rfl⟩⟩
  | _ => none

abbrev Reaches (s t : State World.probe) (u : LinkedUnit) :=
  ∀ m (w : World) d n z, Engine m n [u] (linkState w d s) = .ok () z → z = linkState w d t

/-- A successful prefix step fixes the next probe state. Only peers that
the call actually crosses need to discharge the deferred pair law. -/
structure Frame (s : State World.probe) (u call : LinkedUnit) where
  next : State World.probe
  reached : Reaches s next u
  fx : Effect
  cross : ∀ cf, Except String (PLift (Independent fx cf → Diamond s u call))

def lexical? (s : State World.probe) (call : LinkedUnit) : (u : LinkedUnit) → Option (Frame s u call)
  | (j,.decl .const x e,env) => do
    let p ← MachineIntrinsicBudget.capture? [] s env x e .const
    let r ← SharedPrefix.resolve? env x e
    let ⟨budget, done⟩ ← MachineDeclaration.lexicalBudget? s j (kind := .const) (by decide) r
    return ⟨budget.next, by
      intro m w d n z
      cases m
      · obtain ⟨_, v, value, post⟩ := done
        intro hit
        change runUnits n _ _ = _ at hit
        rw [runUnits_cons_apply, LexicalExchange.postWrite r (kind := .const) (by decide) value] at hit
        rw [post]
        by_cases low : n < 2 <;> simp only [low, ↓reduceIte] at hit <;> cases hit
        rfl
      · exact reached (ReachedCallGuard.peerRuns budget w d n), peerEffects p, fun cf => do
        let some c := call? s call | throw "call not reached at peer"
        let .isTrue same := decEq c.fx cf | throw "call footprint changed"
        let ⟨law⟩ ← c.cross (j := j) p
        return ⟨same ▸ law⟩⟩
  | _ => none

/-- Uncrossed prefix rows only need a singleton success law. A barrier can
never supply a crossed pair, even when it is an inert source declaration. -/
def frame? (s : State World.probe) (call u : LinkedUnit) : Option (Frame s u call) := do
  if let some f := lexical? s call u then return f
  let barrier : ∀ cf, Except String (PLift (Independent none cf → Diamond s u call)) :=
    fun _ => .error "crossed an opaque prefix row"
  if let some a := ScalarFrames.Write.check? u then
    return ⟨{s.assign a.cell a.value with region := 0}, by
      intro m w d n z; cases m
      exact reached (a.evalStep w n _)
      exact reached (a.machineStep w n _), none, barrier⟩
  let .isTrue idle := decEq u.stmt.inert true | none
  let .isTrue tick := decEq (OrderedMachine.pureStart [u]) true | none
  let .isTrue root := decEq s.region 0 | none
  return ⟨s, by
    intro m w d n z
    have h := hoistStep u idle tick (t := linkState w d s) root n
    cases m
    exact h.1 z
    exact h.2 z, none, barrier⟩

end EsmSplit.Approaches.Operations.ReachedPeers
end

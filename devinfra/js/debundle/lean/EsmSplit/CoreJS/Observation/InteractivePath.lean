module

public import EsmSplit.CoreJS.Observation.InteractionLaws
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

/-! A finite branching interface for reached CoreJS operations. A path
does not by itself certify that a program reaches it. Clients must derive
the path from their execution and justify its resume functions. -/

namespace CoreJS.InteractivePath

open Interaction

inductive Event where
  | call (callee receiver : Val) (args : List Val)
  | get (receiver : Val) (key : PropertyKey)
  deriving DecidableEq

def Event.roots : Event → List Val
  | .call f receiver args => f :: receiver :: args
  | .get receiver _ => [receiver]

inductive Path (W : World) (Reply α : Type) where
  | ask (event : Event) (state : State W) (resume : Reply → Option (Path W Reply α))
  | finish (result : Res W α)

variable {W : World} {Reply α : Type}

def step : Path W Reply α → Step W (Path W Reply α) Event Reply α
  | .ask e s k => .ask e e.roots s k
  | .finish r => .finish r

structure Protocol (Reply α : Type) where
  answers : Event → List Reply
  resultRoots : α → List Val
  publicRoots : List Val := []
  publicCells : List Addr := []

def Protocol.contract (p : Protocol Reply α) : Contract Event Reply α where
  admits := fun e r => r ∈ p.answers e
  resultRoots := p.resultRoots
  publicRoots := p.publicRoots

/-- A private frame comparison can replace full equality at every node. -/
abbrev Compare (W : World) :=
  (roots : List Val) → (s t : State W) → Except String (PLift (Visible roots s t))

def exactState [DecidableEq W.σ] : Compare W := fun _ s t => do
  let some ⟨same⟩ := StateMatch.state s t | throw "different interaction states"
  return ⟨.of_eq same⟩

def bindings (cells : List Addr) (s : State W) := cells.map s.cellAt

def values (cells : List Addr) (s : State W) : List Val :=
  (bindings cells s).filterMap fun b => b.bind Binding.value

/-- Read the live cells again at every boundary, including throws. A
changed binding or object reachable only from an export is observable. -/
structure Agrees (cells : List Addr) (roots : List Val) (s t : State W) : Prop where
  bound : bindings cells s = bindings cells t
  seen : Visible (roots ++ values cells s) s t

theorem Agrees.visible {cells roots} {s t : State W} (h : Agrees cells roots s t) :
    Visible roots s t :=
  ⟨h.seen.microtaskErrors, h.seen.snapshot,
    fun v hv => h.seen.values v (List.mem_append_left _ hv), h.seen.errors⟩

def compareAt (compare : Compare W) (cells : List Addr) (roots : List Val) (s t : State W) :
    Except String (PLift (Agrees cells roots s t)) := do
  let .isTrue same := (inferInstance : Decidable (bindings cells s = bindings cells t))
    | throw "different public bindings"
  let ⟨seen⟩ ← compare (roots ++ values cells s) s t
  return ⟨same, seen⟩

inductive Related (p : Protocol Reply α) : Path W Reply α → Path W Reply α → Prop where
  | ok {a s t} (seen : Agrees p.publicCells (p.resultRoots a ++ p.publicRoots) s t) :
      Related p (.finish (.ok a s)) (.finish (.ok a t))
  | raised {v : Val} {s t} (user : v.engineError = false)
      (seen : Agrees p.publicCells (v :: p.publicRoots) s t) :
      Related p (.finish (.throw v s)) (.finish (.throw v t))
  | ask {e : Event} {s t} {f g : Reply → Option (Path W Reply α)}
      (seen : Agrees p.publicCells (e.roots ++ p.publicRoots) s t)
      (live : ∃ r, r ∈ p.answers e)
      (present : ∀ r ∈ p.answers e, ∃ x y, f r = some x ∧ g r = some y)
      (next : ∀ r ∈ p.answers e, ∀ x y, f r = some x → g r = some y → Related p x y) :
      Related p (.ask e s f) (.ask e t g)

theorem Related.equivalent {p : Protocol Reply α} {x y : Path W Reply α} (h : Related p x y) :
    Equivalent p.contract step step x y := by
  refine coinduct (Related p) ?_ h
  intro a b pair
  cases pair with
  | ok seen => exact .ok seen.visible
  | raised user seen => exact .raised user seen.visible
  | ask seen live present next =>
    refine .ask seen.visible live fun r hr => ?_
    obtain ⟨x, y, hx, hy⟩ := present r hr
    exact ⟨x, y, hx, hy, next r hr x y hx hy⟩

def forEachReply {P : Reply → Prop} (check : (r : Reply) → Except String (PLift (P r))) :
    (rs : List Reply) → Except String (PLift (∀ r ∈ rs, P r))
  | [] => .ok ⟨by simp⟩
  | r :: rs => do
    let ⟨h⟩ ← check r
    let ⟨tail⟩ ← forEachReply check rs
    return ⟨fun _ mem => (List.mem_cons.mp mem).elim (fun eq => eq.symm ▸ h) (tail _)⟩

/-- The depth counts open requests. Reaching another request at zero
refuses; only a genuine ending discharges the last obligation. -/
def check [DecidableEq α] (compare : Compare W) (p : Protocol Reply α) :
    Nat → (x y : Path W Reply α) → Except String (PLift (Related p x y))
  | _, .finish (.ok a s), .finish (.ok b t) => do
    let .isTrue same := (inferInstance : Decidable (a = b)) | throw "different return values"
    let ⟨seen⟩ ← compareAt compare p.publicCells (p.resultRoots a ++ p.publicRoots) s t
    return ⟨by subst b; exact .ok seen⟩
  | _, .finish (.throw v s), .finish (.throw u t) => do
    let .isTrue user := (inferInstance : Decidable (v.engineError = false)) | throw "opaque error"
    let .isTrue same := (inferInstance : Decidable (v = u)) | throw "different exceptions"
    let ⟨seen⟩ ← compareAt compare p.publicCells (v :: p.publicRoots) s t
    return ⟨by subst u; exact .raised user seen⟩
  | n + 1, .ask e s f, .ask e' t g => do
    let .isTrue same := (inferInstance : Decidable (e = e')) | throw "different requests"
    let ⟨seen⟩ ← compareAt compare p.publicCells (e.roots ++ p.publicRoots) s t
    match live : p.answers e with
    | [] => throw "no admissible replies"
    | r :: _ =>
      let ⟨all⟩ ← forEachReply (P := fun a =>
          ∃ x y, f a = some x ∧ g a = some y ∧ Related p x y) (fun a => do
        match hx : f a, hy : g a with
        | some x, some y =>
          let ⟨pair⟩ ← check compare p n x y
          return ⟨x, y, hx, hy, pair⟩
        | _, _ => throw "missing reply") (p.answers e)
      return ⟨by
        subst e'
        refine .ask seen ⟨r, by rw [live]; simp⟩ ?_ ?_
        · intro a ha
          obtain ⟨x, y, hx, hy, _⟩ := all a ha
          exact ⟨x, y, hx, hy⟩
        · intro a ha x y hx hy
          obtain ⟨i, j, hi, hj, pair⟩ := all a ha
          cases Option.some.inj (hi.symm.trans hx)
          cases Option.some.inj (hj.symm.trans hy)
          exact pair⟩
  | _, _, _ => .error "incomplete or different paths"

end CoreJS.InteractivePath

namespace CoreJS.InteractivePath.Schedule

variable {W : World}

inductive Reply where
  | production
  | returned (v : Primitive)
  | raised (v : Primitive)

abbrev Tree (W : World) := Path W Reply Unit

def follow {α : Type} (m : M W α) (k : α → State W → Tree W) (s : State W) : Tree W :=
  match m s with
  | .ok a t => k a t
  | .throw v t => .finish (.throw v t)
  | .unknown why t => .finish (.unknown why t)
  | .fuel => .finish .fuel
  | .violated promise => .finish (.violated promise)

/-- Only paths ending normally or in a modeled user throw can witness
the ordinary execution. Invalid plans and unresolved branches have no rule. -/
inductive Runs : Tree W → Res W Unit → Prop where
  | ok {s} : Runs (.finish (.ok () s)) (.ok () s)
  | raised {v : Val} {s} (user : v.engineError = false) : Runs (.finish (.throw v s)) (.throw v s)
  | ask {e s k next result} (hit : k Reply.production = some next) (tail : Runs next result) :
      Runs (.ask e s k) result

theorem follow_runs {α : Type} {s : State W} {m : M W α} {k : α → State W → Tree W}
    {result : Res W Unit} (h : Runs (follow m k s) result)
    (suffix : α → M W Unit)
    (resumeProof : ∀ a t, Runs (k a t) result → suffix a t = result) :
    (m >>= suffix) s = result := by
  rw [M.bind_apply]
  unfold follow at h
  cases hm : m s <;> rw [hm] at h
  · exact resumeProof _ _ h
  all_goals cases h <;> rfl

structure PlanCut (rowsRun : List ρ → M w Unit) (rows : List ρ) (s : State w) where
  event : Event
  state : State w
  dispatch : M w Val
  rest : List ρ
  resume : M w Val → M w Unit
  run : rowsRun rows s = (resume dispatch >>= fun _ => rowsRun rest) state

inductive SegmentExit (run : List ρ → M w Unit) (rows : List ρ) (s : State w) where
  | ended (result : Res w Unit) (ran : run rows s = result)
  | ask (cut : PlanCut run rows s)

/-- A production reply uses the dispatch from the reached configuration,
including its residual fuel. Reported primitive replies have no host effects. -/
def supply (dispatch : M w Val) : Reply → M w Val
  | .production => dispatch
  | .returned v => pure v.val
  | .raised v => throwVal v.val

/-- Each offset is relative to the rows left after the previous request.
Each row receives the original fuel, including rows after a reported reply. -/
def traverse {ρ : Type} (run : List ρ → M w Unit)
    (inspect : ∀ rows s, Nat → Except String (SegmentExit run rows s)) : List Nat → List ρ → State w → Tree w
  | [], rows, s => .finish (run rows s)
  | skip :: plan, rows, s =>
    match inspect rows s skip with
    | .error why => .finish (.unknown (.model why) s)
    | .ok (.ended result _) => .finish result
    | .ok (.ask cut) => .ask cut.event cut.state fun reply =>
      some (follow (cut.resume (supply cut.dispatch reply)) (fun _ => traverse run inspect plan cut.rest) cut.state)

private theorem finish_eq {x r : Res w Unit} (h : Runs (.finish x) r) : x = r := by
  cases h <;> rfl

/-- Following production replies recovers the given execution on the whole list. -/
theorem traverse_runs {run : List ρ → M w Unit}
    {inspect : ∀ rows s, Nat → Except String (SegmentExit run rows s)} {plan : List Nat} {rows : List ρ} {s : State w}
    (h : Runs (traverse run inspect plan rows s) result) : run rows s = result := by
  induction plan generalizing rows s with
  | nil => exact finish_eq h
  | cons skip plan ih =>
    cases found : inspect rows s skip with
    | error why => simp only [traverse, found] at h; cases h
    | ok view =>
      cases view with
      | ended r ran => exact ran.trans (finish_eq (by simpa only [traverse, found] using h))
      | ask cut =>
        simp only [traverse, found] at h
        cases h with
        | ask hit remaining =>
          cases hit
          rw [cut.run]
          exact follow_runs remaining (fun _ => run cut.rest) (fun _ _ tail => ih tail)

/-- Production is mandatory even if a protocol lists only counterfactual
replies. A gap on the actual handler path cannot be hidden by the list. -/
def protocol (answers : Event → List Reply) (globals : List Val) (cells : List Addr) :
    Protocol Reply Unit where
  answers := fun e => .production :: answers e
  resultRoots := fun _ => []
  publicRoots := globals
  publicCells := cells

/-- Verify exports before forcing either path. Both producers use the same
public cells and must account for every reply admitted by the protocol. -/
def checkExported (left right : Option (List (Name × Addr))) (depth : Nat) (compare : Compare W)
    (answers : Event → List Reply) (globals : List Val) (x y : Unit → Tree W)
    (pack : ∀ names, left = some names → (∃ ns, right = some ns ∧ names.Perm ns) →
      Related (protocol answers globals (names.map Prod.snd)) (x ()) (y ()) → α) : Except String α := do
  match hl : left, hr : right with
  | some names, some ns =>
    let .isTrue same := (inferInstance : Decidable (names.Perm ns)) | throw "changed entry bindings"
    let ⟨pair⟩ ← check compare (protocol answers globals (names.map Prod.snd)) depth (x ()) (y ())
    return pack names hl ⟨ns, hr, same⟩ pair
  | _, _ => throw "entry did not link"

theorem productionBranch {answers globals cells} {a b : Tree W}
    (h : Related (protocol answers globals cells) a b) :
    ∃ x y, Runs a x ∧ Runs b y ∧
      Related (protocol answers globals cells) (.finish x) (.finish y) := by
  induction h with
  | ok seen => exact ⟨_, _, .ok, .ok, .ok seen⟩
  | raised user seen => exact ⟨_, _, .raised user, .raised user, .raised user seen⟩
  | ask seen live present next ih =>
    obtain ⟨a, b, ha, hb⟩ := present .production (by simp [protocol])
    obtain ⟨x, y, hx, hy, ends⟩ := ih .production (by simp [protocol]) a b ha hb
    exact ⟨x, y, .ask ha hx, .ask hb hy, ends⟩

end CoreJS.InteractivePath.Schedule

end

module

public import EsmSplit.CoreJS.InteractionLaws
public import EsmSplit.CoreJS.StateMatch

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

end

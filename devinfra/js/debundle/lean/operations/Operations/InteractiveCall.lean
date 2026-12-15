module

public import Operations.GraphTrace
public import EsmSplit.CoreJS.InteractionLaws
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

/-! One open direct initializer per installed schedule. Everything before
the cut (including evaluation of arguments) and after the reply runs in
the ordinary evaluator. The protocol supplies primitive, state-preserving
replies at this one cut only. Other calls use the fixed world. -/

namespace EsmSplit.Approaches.Operations.InteractiveCall

open CoreJS CoreJS.Interaction CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

structure Request where
  callee : Val
  receiver : Val
  args : List Val
  deriving DecidableEq

abbrev Answer := Except Primitive Primitive

structure Protocol where
  operation : String
  answers : List Answer

def Protocol.contract (p : Protocol) : Contract Request Answer Unit where
  admits := fun e r => e.callee = .host p.operation ∧ r ∈ p.answers
  resultRoots := fun _ => []

variable {w : World} {d : Display} {n : Nat} {p q : Program} {spec : Protocol}

/-- The proof field pins the continuation *and* the pre-reply store to
the actual linked execution, not just a matching request label. -/
structure Cut (p : Program) (w : World) (d : Display) (n : Nat) where
  id : Nat
  call : OpenCall w
  state : State w
  reached : Reaches p d callFn n id call state

def locate (p : Program) (w : World) (d : Display) (n count : Nat) :
    Except String (Cut p w d n) := do
  let linked := (← checkLink p).forWorld w d
  let units := executableUnits linked
  let pre := units.take count
  let .isTrue root := (inferInstance : Decidable (linked.ready.region = 0))
    | throw "not at root"
  match shape : units.drop count with
  | (id, .decl .const x (.call f args), env) :: rest =>
    match reached : suspend callFn n pre id env x f args rest linked.ready with
    | .ok call state =>
      return ⟨id, call, state, linked, pre, env, x, f, args, rest, root,
        (List.take_append_drop count units).symm.trans (congrArg (pre ++ ·) shape), reached⟩
    | _ => throw "did not reach initializer"
  | _ => throw "expected direct const call"

def Cut.request (a : Cut p w d n) : Request := ⟨a.call.callee, .undef, a.call.args⟩

def answer (r : Answer) : M w Val :=
  match r with
  | .ok v => pure v.val
  | .error v => throwVal v.val

def Cut.finish (a : Cut p w d n) (r : Answer) : Res w Unit :=
  a.call.invoke (fun _ _ _ => answer r) a.state

/-- Nothing is precomputed or recorded in a cursor. A present answer
runs the continuation (or propagates the throw). -/
def Cut.step (a : Cut p w d n) : Option Answer → Step w (Option Answer) Request Answer Unit
  | none => .ask a.request (a.call.callee :: .undef :: a.call.args) a.state (fun r => some (some r))
  | some r => .finish (a.finish r)

def Ended : Res w Unit → Prop
  | .ok () _ => True
  | .throw v _ => v.engineError = false
  | _ => False

def SameEnd (a b : Res w Unit) := Ended a ∧ a = b

def checkEnd [DecidableEq w.σ] (a b : Res w Unit) : Except String (PLift (SameEnd a b)) :=
  match a, b with
  | .ok () s, .ok () t => do
    let some ⟨same⟩ := StateMatch.state s t | throw "normal state changed"
    return ⟨True.intro, by rw [same]⟩
  | .throw v s, .throw u t => do
    let .isTrue user := (inferInstance : Decidable (v.engineError = false))
      | throw "opaque diagnostic"
    let .isTrue value := (inferInstance : Decidable (v = u)) | throw "exception changed"
    let some ⟨same⟩ := StateMatch.state s t | throw "throw state changed"
    return ⟨user, by rw [value, same]⟩
  | _, _ => .error "incomplete or different endings"

def branches [DecidableEq w.σ] (a : Cut p w d n) (b : Cut q w d n) : (rs : List Answer) →
    Except String (PLift (∀ r ∈ rs, SameEnd (a.finish r) (b.finish r)))
  | [] => .ok ⟨by simp⟩
  | r :: rs => do
    let ⟨now⟩ ← checkEnd (a.finish r) (b.finish r)
    let ⟨later⟩ ← branches a b rs
    return ⟨fun _ h => (List.mem_cons.mp h).elim (fun eq => eq.symm ▸ now) (later _)⟩

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol) where
  source : Cut p w d n
  target : Cut q w d n
  request : source.request = target.request
  host : source.call.callee = .host spec.operation
  state : source.state = target.state
  live : ∃ r, r ∈ spec.answers
  complete : ∀ r ∈ spec.answers, SameEnd (source.finish r) (target.finish r)

/-- Check the protocol's entire domain. There is no separate list of
selected paths or recorded choices. -/
def check (p q : Program) (w : World) [DecidableEq w.σ] (d : Display) (n i j : Nat)
    (spec : Protocol) : Except String (Certificate p q w d n spec) := do
  let a ← locate p w d n i
  let b ← locate q w d n j
  let .isTrue request := (inferInstance : Decidable (a.request = b.request))
    | throw "request changed"
  let .isTrue host := (inferInstance : Decidable (a.call.callee = .host spec.operation))
    | throw "unexpected callee"
  let some ⟨state⟩ := StateMatch.state a.state b.state | throw "state at request changed"
  match live : spec.answers with
  | [] => throw "empty protocol"
  | r :: _ =>
    let ⟨complete⟩ ← branches a b spec.answers
    return ⟨a, b, request, host, state, ⟨r, by rw [live]; simp⟩, complete⟩

theorem Certificate.equivalent (cert : Certificate p q w d n spec) :
    Equivalent spec.contract cert.source.step cert.target.step none none := by
  have same := cert.request
  simp only [Cut.request, Request.mk.injEq] at same
  apply Equivalent.ask (e := cert.source.request) (roots := cert.source.call.callee :: .undef ::
    cert.source.call.args) (s := cert.source.state) (t := cert.target.state)
    (f := fun r => some (some r)) (g := fun r => some (some r)) rfl
    (by simp only [Cut.step, cert.request, same.1, same.2.2]) (.of_eq cert.state)
  · obtain ⟨r, hr⟩ := cert.live
    exact ⟨r, cert.host, hr⟩
  · intro r hr
    refine ⟨some r, some r, rfl, rfl, Equivalent.of_layer ?_⟩
    obtain ⟨ended, equal⟩ := cert.complete r hr.2
    rw [Cut.step, Cut.step, ← equal]
    generalize cert.source.finish r = result at ended ⊢
    cases result <;> simp only [Ended] at ended
    · exact .ok (.refl _ _)
    · exact .raised ended (.refl _ _)
    all_goals contradiction

/-- When the actual handler realizes one allowed answer, both complete
runs have that branch's ending. There is only one handler premise, on
the source; the target uses the matched request and store. -/
theorem Certificate.realize (cert : Certificate p q w d n spec) {r : Answer}
    (allowed : r ∈ spec.answers)
    (reply : callFn n cert.source.call.callee .undef cert.source.call.args cert.source.state =
      answer r cert.source.state) :
    SameEnd (runProgram w d (n + 2) p) (runProgram w d (n + 2) q) := by
  have same := cert.request
  simp only [Cut.request, Request.mk.injEq] at same
  have other := reply
  rw [same.1, same.2.2, cert.state] at other
  rw [cert.source.reached.runProgram, cert.target.reached.runProgram]
  have good := cert.complete r allowed
  simp only [Cut.finish, OpenCall.invoke, M.bind_apply, reply, other] at good ⊢
  exact good

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n spec)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output) :
    ∃ a : Cut state.installed w state.startupDisplay n, ∃ b : Cut output w state.startupDisplay n,
      Equivalent spec.contract a.step b.step none none ∧ Equivalent spec.contract b.step a.step none none := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  exact ⟨cert.source, cert.target, cert.equivalent, cert.equivalent.symm⟩

end EsmSplit.Approaches.Operations.InteractiveCall

end

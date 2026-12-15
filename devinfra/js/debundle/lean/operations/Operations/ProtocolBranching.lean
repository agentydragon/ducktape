module

public import Operations.PrefixOutcomes

@[expose] public section

namespace EsmSplit.Approaches.Operations.ProtocolBranching

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

/-- The first interaction is a direct call. Its finite replies do not
change state. Further interactions run in the ordinary evaluator. -/
inductive Reply where
  | returned (value : Val)
  | raised (error : Val)
  deriving DecidableEq

structure Protocol where
  operation : String
  receiver : Val
  arguments : List Val
  allowed : List Reply

variable {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol}

def Reply.result (r : Reply) (s : State w) : Res w Val :=
  match r with
  | .returned v => .ok v s
  | .raised e => .throw e s

/-- Substitute a reply only at this suspension. A throw skips the
initializer assignment and the entire continuation. -/
def finish (c : OpenCall w) (s : State w) (r : Reply) : Res w Unit :=
  c.invoke (fun _ _ _ => r.result) s

def Observed : Res w Unit → Prop
  | .ok () _ | .throw _ _ => True
  | _ => False

structure Request (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol) where
  site : TerminalCall
  rest : List LinkedUnit
  atCall : State w
  operation : site.callee = .host spec.operation
  receiver : spec.receiver = .undef
  arguments : [site.argument] = spec.arguments
  source : Reaches p d callFn (n + 2) site.id (site.withRest callFn n rest) atCall
  target : Reaches q d callFn (n + 2) site.id (site.withRest callFn n rest) atCall

def Request.call (req : Request p q w d n spec) : OpenCall w :=
  req.site.withRest callFn n req.rest

/-- Inspect the linked prefix once. The common request includes the
result address, region and captured suffix, even after an exchange. -/
def locate (cut : ExchangeCut.Checked p q) (w : World) (d : Display)
    (n count : Nat) (spec : Protocol) : Except String (Request p q w d n spec) := do
  let linked := cut.pair.before.forWorld w d
  let .isTrue root := (inferInstance : Decidable (linked.ready.region = 0)) | throw "not at root"
  let ⟨s, ⟨before⟩⟩ ← PrefixOutcomes.advance p w d n count (executableUnits linked) linked.ready (.start linked root)
  match shape : (executableUnits linked).drop count with
  | [] => throw "missing request"
  | u :: rest =>
    have cursor : AfterPrefix p d callFn n (u :: rest) s := shape ▸ before
    match found : directInitializer? s u with
    | none => throw "expected direct initializer"
    | some site =>
      let .isTrue exactRequest := (inferInstance : Decidable
        (site.callee = .host spec.operation ∧ spec.receiver = .undef ∧ [site.argument] = spec.arguments))
        | throw "request mismatch"
      let .isTrue outside := (inferInstance : Decidable (site.id ∉ cut.left.map LinkedUnit.id))
        | throw "request inside exchange"
      have hit := cursor.reaches found
      return ⟨site, rest, { s with region := site.id + 1 }, exactRequest.1, exactRequest.2.1,
        exactRequest.2.2, hit, cut.reaches outside hit⟩

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol)
    extends Request p q w d n spec where
  nonempty : spec.allowed ≠ []
  complete : ∀ r ∈ spec.allowed, Observed (finish toRequest.call atCall r)

def checkReplies (c : OpenCall w) (s : State w) : (rs : List Reply) →
    Except String (PLift (∀ r ∈ rs, Observed (finish c s r)))
  | [] => .ok ⟨by simp⟩
  | r :: rs => do
    let current ← (show Except String (PLift (Observed (finish c s r))) from
      match finish c s r with
      | .ok () _ => .ok ⟨True.intro⟩
      | .throw _ _ => .ok ⟨True.intro⟩
      | .fuel => .error "reply exhausted fuel"
      | .unknown _ _ => .error "unanswered reply branch"
      | .violated _ => .error "reply violated a premise")
    let ⟨tail⟩ ← checkReplies c s rs
    return ⟨by
      intro a mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact current.down
      · exact tail a later⟩

def check (req : Request p q w d n spec) (cases : List Reply) :
    Except String (Certificate p q w d n spec) := do
  let .isTrue nonempty := (inferInstance : Decidable (spec.allowed ≠ [])) | throw "empty protocol"
  let .isTrue coverage := (inferInstance : Decidable (spec.allowed.Perm cases)) | throw "incomplete protocol"
  let ⟨done⟩ ← checkReplies req.call req.atCall cases
  return ⟨req, nonempty, fun r mem => done r (coverage.mem_iff.mp mem)⟩

def Certificate.reverse (cert : Certificate p q w d n spec) : Certificate q p w d n spec :=
  ⟨⟨cert.site, cert.rest, cert.atCall, cert.operation, cert.receiver, cert.arguments,
    cert.target, cert.source⟩, cert.nonempty, cert.complete⟩

/-- The open check also covers ordinary startup whenever its handler
supplies the selected reply. It does not posit several answers from
one deterministic world. -/
theorem Certificate.realize (cert : Certificate p q w d n spec) {r : Reply}
    (allowed : r ∈ spec.allowed)
    (reply : callFn (n + 2) (.host spec.operation) spec.receiver spec.arguments cert.atCall =
      r.result cert.atCall) :
    Observed (runProgram w d (n + 4) p) ∧
    runProgram w d (n + 4) p = runProgram w d (n + 4) q := by
  rw [cert.source.runProgram, cert.target.runProgram]
  refine ⟨?_, rfl⟩
  have done := cert.complete r allowed
  rw [cert.receiver, ← cert.arguments, ← cert.operation] at reply
  simp only [finish, Request.call, OpenCall.invoke, TerminalCall.withRest, M.bind_apply] at done ⊢
  rw [reply]
  exact done

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n spec)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output) :
    Nonempty (Certificate state.installed output w state.startupDisplay n spec) ∧
    Nonempty (Certificate output state.installed w state.startupDisplay n spec) := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  exact ⟨⟨cert⟩, ⟨cert.reverse⟩⟩

end EsmSplit.Approaches.Operations.ProtocolBranching

end

module

public import Checker.Footprint.Classes

public section

/-! [[Construct]] for local constructors. The callbacks run the machine at
the smaller fuel bound, including when a superclass is itself derived. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : Probe}

abbrev Constructs (n : Nat) := ∀ (s : Probe) (target callee : Val) (args : List Val),
  Search (Run s (fun w => (Machine.construct n target callee args : M w Val)))

abbrev Activations (n : Nat) := ∀ (s : Probe) (c : Machine.Control), evaluates c = true →
  Search (Run s (fun w => (Machine.run n (c, []) : M w Machine.Ret)))

private def fields? (n : Nat) (run : Activations n) (env : Env) (a : Addr) (fs : List (PropertyKey × Expr)) :
    Search (Run s (fun w => (Machine.run n (.fields env a fs, []) >>= Machine.Ret.unit? : M w Unit))) := do
  (← run s (.fields env a fs) rfl).then_ fun r _ => by
    cases r <;> first | exact blind_pure _ | exact blind_unknown _

private def statements? (n : Nat) (run : Activations n) (env : Env) (ss : List Stmt) :
    Search (Run s (fun w => (Machine.run n (.stmts env ss, []) >>= Machine.Ret.flow? : M w Flow))) := do
  (← run s (.stmts env ss) rfl).then_ fun r _ => by
    cases r <;> first | exact blind_pure _ | exact blind_unknown _

private def receiver? (proto : Val) :
    Search (Run s (fun w => (constructorReceiver proto : M w Addr))) := do
  (← Run.ofBlind fun _ => by cases proto <;> first | exact blind_pure _ | exact blind_unknown _).bind
    fun parent => alloc? { proto := some parent, props := [] }

private def result? (receiver result : Val) :
    Search (Run s (fun w => (baseConstructorResult receiver result : M w Val))) :=
  match result with
  | .host _ => failure
  | .obj a => return .ret (Val.obj a)
  | .error k msg => return .ret (Val.error k msg)
  | .undef | .null | .bool _ | .str _ | .num _ | .bigint _ | .symbol _ => return .ret receiver

private def parent? (n : Nat) (construct : Constructs n) (target : Val) (parent : Option Addr) (args : List Val) :
    Search (Run s (fun w => (constructParent (Machine.construct n target) parent args : M w Val))) :=
  match parent with
  | none => failure
  | some p => do
    (← isConstructor? p).bind fun _ =>
      Run.branch (fun _ => construct _ target (.obj p) args) (fun _ => failure)

private def derivedFields? (n : Nat) (run : Activations n) (closed : Env) (receiver : Val)
    (fs : List (PropertyKey × Expr)) : Search (Run s (fun w => (initDerivedFields
      (fun env a fs => Machine.run n (.fields env a fs, []) >>= Machine.Ret.unit?) closed receiver fs : M w Unit))) :=
  Run.branch (fun _ => return .ret ()) fun _ =>
    match receiver with
    | .obj a => fields? n run { closed with this := .obj a } a fs
    | _ => failure

/-- An explicit return can replace the receiver, including the object on
which the next derived constructor will install its fields. -/
private def body? (n : Nat) (run : Activations n) (f : Func) (closed : Env) (this : Addr) (args : List Val)
    (target : Val) : Search (Run s (fun w => (do
      let env ← enterFunction f closed (.obj this) args target
      let result ← match ← Machine.run n (.stmts env f.body, []) >>= Machine.Ret.flow? with
        | .ret value => pure value
        | _ => pure .undef
      baseConstructorResult (.obj this) result : M w Val))) := do
  (← enterFunction? f closed (.obj this) args target).bind fun env => do
    (← statements? n run env f.body).bind fun flow => by
      cases flow with
      | ret v => exact result? (.obj this) v
      | _ => exact result? (.obj this) .undef

private def superArgs? (n : Nat) (run : Activations n) (env : Env) (args : List Val) :
    (superArgs : SuperCall) → (s : Probe) →
    Search (Run s (fun w => (evalSuperArguments
      (fun es => Machine.run n (.args env es, []) >>= Machine.Ret.vals?) env args superArgs : M w (List Val))))
  | .explicit es, s => do
    (← run s (.args env es) rfl).then_ fun r _ => by
      cases r <;> first | exact blind_pure _ | exact blind_unknown _
  | .forward, s => do
    let checked : Run s (fun w => (checkArrayIteratorNext "arguments spread uses a modified array iterator" : M w Unit)) ←
      (← object? (s := s) arrayIteratorProto).then_ fun _ _ => by
        repeat' first | exact blind_pure _ | exact blind_unknown _ | split
    checked.bind fun _ => return .ret args
  | .conditional choice yes no, _ => do
    (← readVar? env choice).run.bind fun
      | .bool true => superArgs? n run env args yes _
      | .bool false => superArgs? n run env args no _
      | _ => failure

private def capture? (env : Env) (receiver : Val) (captured : Bool) :
    Search (Run s (fun w => (initCapturedReceiver env receiver captured : M w Unit))) :=
  Run.branch (fun _ => initVar? env derivedReceiverName receiver) (fun _ => return .ret ())

/-- Dispatch on the constructor read from memory. A derived body selects
its parent after the prefix and checks it again after the super arguments.
The new target stays fixed throughout the chain. -/
def constructLocal? (n : Nat) (construct : Constructs n) (run : Activations n) (target : Val) (a : Addr)
    (args : List Val) : Search (Run s (fun w => (Machine.construct (n+1) target (.obj a) args : M w Val))) := by
  unfold Machine.construct dispatchConstruct
  refine do (← object? a).bind fun o => ?_
  cases o.code with
  | none => exact failure
  | some code =>
    cases code with
    | derived => exact do
      (← object? a).bind fun c => parent? n construct target c.proto args
    | derivedFields closed fs => exact do
      (← object? a).bind fun c => do
        (← parent? n construct target c.proto args).bind fun receiver => do
          (← derivedFields? n run closed receiver fs).bind fun _ => return .ret receiver
    | derivedBody before superArgs body closed fs =>
      let captured := capturesDerivedReceiver before superArgs
      refine do
        (← enterFunction? (derivedScope before superArgs body captured) closed .undef args target).bind fun env => do
          (← statements? n run env before).bind fun flow => ?_
      cases flow with
      | normal =>
        refine do
          (← object? a).bind fun parent => do
            (← superArgs? n run env args superArgs _).bind fun argv => do
              (← object? a).bind fun _ =>
                Run.branch (fun _ => failure) fun _ => do
                  (← parent? n construct target parent.proto argv).bind fun receiver => do
                    (← capture? env receiver captured).bind fun _ => do
                      (← derivedFields? n run closed receiver fs).bind fun _ => do
                        (← statements? n run { env with this := receiver } body.body).bind fun result => ?_
        cases result with
        | normal => exact return .ret receiver
        | ret value =>
          cases value with
          | obj a => exact return .ret (Val.obj a)
          | error k msg => exact return .ret (Val.error k msg)
          | undef => exact return .ret receiver
          | _ => exact failure
        | _ => exact failure
      | _ => exact failure
    | closure f closed fs =>
      refine Run.branch (fun _ => failure) fun _ => ?_
      refine do
        (← getOwn? n target (.str "prototype")).run.bind fun proto => do
          (← receiver? proto).bind fun this => do
            (← fields? n run { closed with this := .obj this } this fs).bind fun _ => ?_
      cases f.opaqueBody with
      | some => exact failure
      | none => exact body? n run f closed this args target
    | _ => exact failure

end Debundle.Checker.Footprint
end

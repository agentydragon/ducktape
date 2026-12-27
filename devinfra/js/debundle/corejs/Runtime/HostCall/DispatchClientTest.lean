module

import CoreJS.Machine.Basic
import CoreJS.Modules.LinkWorld
import CoreJS.Split.Footprints
import CoreJS.Equivalence.SyntaxMatch
import SplitPlan.Splitter

public section

open CoreJS CoreJS.LinkedBehavior

private def reader : Func :=
  .mk (.binding ⟨1, "read"⟩) .normal false [] [.ret (.var "value")]

/-- Save the supplied handle before throwing. A later request can use only
that saved handle and forwards the callback's actual answer. -/
private abbrev host : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host (.embedder "register") _ [.handle k] false, _ =>
      (.throw (.prim (.str "registration failed")), some k)
    | .host (.embedder "recall") _ [] false, some k => (.call (.handle k) (.prim .undef) [], some k)
    | .value v, st => (.done v, st)
    | _, st => (.unknown "unexpected host request", st)

private def callSaved (fuel : Nat) : M host Val :=
  Machine.converse fuel hostCode [] (.host (.embedder "recall") (.prim .undef) [] false)

private def statements (name : HostIdentity) : List Stmt :=
  [.decl .let_ "value" (.bool false), .funDecl reader,
   .decl .const "result" (.call (.host name) [.var "read"])]

private def bundle : SplitPlan.UnitSummaries :=
  [{ src := "", defs := ["value"], effect := true },
   { src := "", defs := ["read"], lazy := ["value"] },
   { src := "", defs := ["result"], eager := ["read"], effect := true }]

private def spec : SplitPlan.ModuleAssignment :=
  { entry := "entry.mjs", order := ["reader.mjs"]
    modules := [("reader.mjs", [0, 1]), ("entry.mjs", [2])] }

private def check (name : HostIdentity) : IO Unit := do
  let body := statements name
  let plan := SplitPlan.mkPlan bundle spec
  unless decide (SplitPlan.Valid bundle spec plan ∧ FootprintsOfSyntax body bundle ∧ OrderKept body plan) do
    throw (IO.userError "expected a valid ordered split")
  let moved := splitProgram body bundle plan
  let some entry := moved.find "entry.mjs" | throw (IO.userError "missing entry")
  unless decide (entry.imports = [⟨"reader.mjs", [{ imported := "read", localName := "read" }]⟩]) do
    throw (IO.userError "expected an imported reader")
  for p in [Program.single body, moved] do
    let linked := (← IO.ofExcept (checkLink p)).forWorld host []
    let [first, hoisted, (id, .decl .const x (.call (.host callee) [.var "read"]), env)] :=
        unitsOf linked.linked
      | throw (IO.userError "expected a live initializer, reader and registration")
    let .ok () ready := Machine.runUnits 64 [first, hoisted] linked.ready
      | throw (IO.userError "did not reach the direct call")
    let s := { ready with region := id + 1 }
    let .ok (.obj a) _ := readVar env "read" s | throw (IO.userError "missing reader argument")
    let some result := env.vars.lookup x | throw (IO.userError "missing result cell")
    unless callee == name && s.cellAt result == some ⟨none, false⟩ do
      throw (IO.userError "wrong callee or already initialized result")
    let some o := s.objAt a | throw (IO.userError "missing reader object")
    let some (.closure fn closed []) := o.code | throw (IO.userError "expected a closure")
    let some cell := first.env.vars.lookup "value" | throw (IO.userError "missing owner binding")
    unless linked.ready.region == 0 && o.proxy.isNone && (SyntaxMatch.funcEq fn reader).isSome &&
        closed.vars.lookup "value" == some cell && s.cellAt cell == some ⟨some (.bool false), true⟩ do
      throw (IO.userError "expected the hoisted reader of the live owner cell")
    if name == .embedder "register" then
      let .throw (.str "registration failed") t := Machine.runProgram host [] 64 p
        | throw (IO.userError "registration did not throw")
      let some k := t.world.state | throw (IO.userError "registration lost the handle")
      unless t.world.handed[k]? == some a && t.cellAt result == some ⟨none, false⟩ do
        throw (IO.userError "registration saved a different object or initialized the result")
      let .ok (.bool false) before := callSaved 9 t | throw (IO.userError "lost the initial value")
      let .ok () after := writeVar first.env "value" (.bool true) before
        | throw (IO.userError "failed to advance the captured cell")
      let .ok (.bool true) _ := callSaved 9 after | throw (IO.userError "retained a snapshot")
    else
      let .ok () t := Machine.runProgram host [] 64 p | throw (IO.userError "native call failed")
      unless t.world.handed.isEmpty && t.cellAt result == some ⟨some (.bool false), false⟩ do
        throw (IO.userError s!"{name} handed off the reader or returned the wrong result")

private inductive Delivery where
  | normal
  | caught
  | propagated
  | suffixThrow
  deriving BEq

/-- Forward the actual callback value, catch its exception as a value, or
propagate the exception. Recall has access only to the saved slot. -/
private def reentrant (mode : Delivery) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host (.embedder "register") _ [.handle k] false, _ =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], some k)
    | .host (.embedder "recall") _ [] false, some k => (.call (.handle k) (.prim .undef) [], some k)
    | .value (.prim (.bool v)), st => (.done (.prim (.bool v)), st)
    | .value v, st =>
      if mode == .normal || mode == .suffixThrow then (.done v, st)
      else (.unknown "expected callback throw", st)
    | .threw e, st =>
      match mode with
      | .caught => (.done e, st)
      | .propagated => (.throw e, st)
      | _ => (.unknown "unexpected callback throw", st)
    | _, st => (.unknown "unexpected conversation", st)

/-- The mutant writes the parameter instead of the live binding. In both
versions the callback returns or throws 7. Only the suffix and later recall
can reveal the lost write. -/
private def checkMutation (mode : Delivery) (mutant : Bool) : IO Unit := do
  let target := if mutant then "replace" else "value"
  let exit := if mode == .caught || mode == .propagated then Stmt.throw (.num 7) else .ret (.num 7)
  let callback := Func.mk (.binding ⟨1, "read"⟩) .normal false ["replace"]
    [.ite (.var "replace") (.block [.expr (.assign (.var target) (.var "replace")), exit]) (.ret (.var "value"))]
  let suffix := if mode == .suffixThrow then Stmt.throw (.var "value") else .decl .const "seen" (.var "value")
  let body : List Stmt := [.decl .let_ "value" (.bool false), .funDecl callback,
    .decl .const "result" (.call (.host (.embedder "register")) [.var "read"]), suffix]
  let defs := if mode == .suffixThrow then [] else ["seen"]
  let rows := bundle ++ [{ src := "", defs, eager := ["value"], effect := true }]
  let layout := { spec with modules := [("reader.mjs", [0, 1]), ("entry.mjs", [2, 3])] }
  let plan := SplitPlan.mkPlan rows layout
  unless decide (SplitPlan.Valid rows layout plan ∧ FootprintsOfSyntax body rows ∧ OrderKept body plan) do
    throw (IO.userError "invalid reentrant split")
  for p in [Program.single body, splitProgram body rows plan] do
    let linked ← IO.ofExcept (checkLink p)
    let some (_, env) := linked.linked.find? (fun (m, _) => m.name == p.entry)
      | throw (IO.userError "missing entry environment")
    let some result := env.vars.lookup "result" | throw (IO.userError "missing result")
    let world := reentrant mode
    let t : State world ← match Machine.runProgram world [] 64 p with
      | .throw (.num 7) t =>
        let some seen := env.vars.lookup "seen" | throw (IO.userError "missing suffix cell")
        unless mode == .propagated && t.cellAt seen == some ⟨none, false⟩ do
          throw (IO.userError "expected propagation before the suffix")
        pure t
      | .throw (.bool v) t =>
        unless mode == .suffixThrow && v == !mutant do throw (IO.userError "throwing suffix lost the write")
        pure t
      | .ok () t =>
        let some seen := env.vars.lookup "seen" | throw (IO.userError "missing suffix cell")
        unless (mode == .normal || mode == .caught) && t.cellAt seen == some ⟨some (.bool (!mutant)), false⟩ do
          throw (IO.userError "normal suffix lost the write")
        pure t
      | _ => throw (IO.userError "unexpected initializer outcome")
    let expected := if mode == .propagated then none else some (Val.num 7)
    unless t.cellAt result == some ⟨expected, false⟩ do
      throw (IO.userError "wrong initializer reply or assignment after throw")
    let .ok (.bool v) _ := Machine.converse 22 hostCode [] (.host (.embedder "recall") (.prim .undef) [] false) t
      | throw (IO.userError "could not recall retained callback")
    unless v == !mutant do throw (IO.userError "saved callback missed the mutation")

def main : IO Unit := do
  check (.embedder "register")
  check Array.isArrayHandle
  check Object.hasOwnHandle
  for mode in [Delivery.normal, .caught, .propagated, .suffixThrow] do
    checkMutation mode false
    checkMutation mode true

end

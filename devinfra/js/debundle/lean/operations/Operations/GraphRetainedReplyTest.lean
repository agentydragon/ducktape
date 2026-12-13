module

import Operations.GraphRetainedReply
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private abbrev replyWorld (throwReply : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "register", state => some (.identity "register", state)
    | .binding "observe", state => some (.identity "observe", state)
    | _, _ => none
  talk := fun
    | .host "register" _ [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], state ++ ["register"])
    | .host "observe" _ [.prim (.bool true)] false, state =>
      (.done (.prim (.bool true)), state ++ ["observe"])
    | .threw _, state =>
      if throwReply then (.throw (.prim (.str "registration failed")), state ++ ["callback-threw"])
      else (.done (.prim (.bool true)), state ++ ["callback-threw"])
    | _, state => (.unknown "unexpected retained-reply conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private def changedFalseBranch (candidate : Program) : Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "entry.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        match stmt with
        | .ite (.var "result") yes _ => (id, .ite (.var "result") yes (.expr .undef))
        | _ => (id, stmt) } }

private structure ReachedRegistration (p : Program) (w : World) where
  site : TerminalCall
  suffix : List LinkedUnit
  atCall : State w
  hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 suffix) atCall
  callee : site.callee = .host "register"
  address : Addr
  argument : site.argument = .obj address
  route : hostFallback atCall "register" address
  object : Obj
  allocated : atCall.objAt address = some object

private def findRegistration {p : Program} {w : World}
    (linked : CheckedLink p w []) (root : linked.ready.region = 0) :
    (pre : List LinkedUnit) → (state : State w) →
      (prefixRun : DirectCallSchedule.run callFn 100 pre linked.ready = .ok () state) →
      (units : List LinkedUnit) →
      (cut : executableUnits linked = pre ++ units) → IO (ReachedRegistration p w)
  | _, _, _, [], _ => throw (IO.userError "no reachable register(callback) initializer")
  | pre, state, prefixRun, unit :: rest, cut => do
    match checked : directInitializer? state unit with
    | some site =>
      if callee : site.callee = .host "register" then
        match argument : site.argument with
        | .obj address =>
          let atCall := { state with region := site.id + 1 }
          if route : hostFallback atCall "register" address then
            match allocated : atCall.objAt address with
            | some object =>
              have hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 rest) atCall := by
                obtain ⟨env, x, f, arg, callShape, suspended⟩ :=
                  suspend_checked (dispatch := callFn) (n := 96) prefixRun checked rest
                refine ⟨linked, pre, env, x, .var f, [.var arg], rest, root, ?_, suspended⟩
                change executableUnits linked = _
                rw [cut, callShape]
              return ⟨site, rest, atCall, hit, callee, address, argument, route, object, allocated⟩
            | none => throw (IO.userError "the callback object was not live")
          else throw (IO.userError "the registration did not take the retained host route")
        | _ => throw (IO.userError "the reached initializer did not pass a callback object")
    | none => pure ()
    match ran : DirectCallSchedule.run callFn 100 [unit] state with
    | .ok () next =>
      have nextPrefix : DirectCallSchedule.run callFn 100 (pre ++ [unit]) linked.ready = .ok () next := by
        rw [CoreJS.HoistedFunctionLink.run_append]
        simp only [M.bind_apply, prefixRun, ran]
      have nextCut : executableUnits linked = (pre ++ [unit]) ++ rest := by
        rw [cut]
        simp [List.append_assoc]
      findRegistration linked root (pre ++ [unit]) next nextPrefix rest nextCut
    | _ => throw (IO.userError "a unit before register(callback) did not complete")
termination_by _ _ _ units _ => units.length

private def reachRegistration (graph : GraphState) (throwReply : Bool) :
    IO (ReachedRegistration graph.installed (replyWorld throwReply)) := do
  let original ← IO.ofExcept graph.originalLink
  let world := replyWorld throwReply
  let linked := original.link.forWorld world []
  if root : linked.ready.region = 0 then
    return ← findRegistration linked root [] linked.ready rfl (executableUnits linked) rfl
  else throw (IO.userError "the source graph did not link at its root")

private def checkActualWorld (graph moved : GraphState) (throwReply : Bool)
    (reached : ReachedRegistration graph.installed (replyWorld throwReply)) : IO Unit := do
  let output := moved.layout.installed
  if reached.suffix.isEmpty then throw (IO.userError "the reached host call has no suffix")
  let actual := runProgram (replyWorld throwReply) [] 100 output
  let some cells := exports (replyWorld throwReply) output | throw (IO.userError "missing moved exports")
  let some live := cells.lookup "live" | throw (IO.userError "missing live-cell export")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing suffix export")
  let some observed := cells.lookup "observed" | throw (IO.userError "missing second-interaction export")
  match throwReply, actual with
  | false, .throw (.str "normal reply") final =>
    unless (final.world.state : List String) == ["register", "callback-threw", "observe"] &&
        !final.world.handed.isEmpty do
      throw (IO.userError "the normal reply lost the reentrant and suffix interactions")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨some (.bool true), false⟩ &&
        final.cellAt observed == some ⟨some (.bool true), false⟩ &&
        final.cellAt reached.site.result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "normal reentry lost its live export, second interaction, or abrupt suffix")
    let mutant := changedFalseBranch output
    match runProgram (replyWorld throwReply) [] 100 mutant with
    | .throw (.str "normal reply") next =>
      unless (next.world.state : List String) == (final.world.state : List String) &&
          !next.world.handed.isEmpty &&
          next.cellAt live == final.cellAt live && next.cellAt seen == final.cellAt seen &&
          next.cellAt observed == final.cellAt observed do
        throw (IO.userError "the unobserved false-branch edit changed the actual dialogue")
    | _ => throw (IO.userError "the unobserved false-branch edit changed the ending")
    match checkMoveSchedule [] graph.installed mutant true with
    | .error _ => pure ()
    | .ok _ => throw (IO.userError "the checked move accepted the changed false branch")
  | true, .throw (.str "registration failed") final =>
    unless (final.world.state : List String) == ["register", "callback-threw"] &&
        !final.world.handed.isEmpty &&
        final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨none, false⟩ &&
        final.cellAt observed == some ⟨none, false⟩ &&
        final.cellAt reached.site.result == some ⟨none, false⟩ do
      throw (IO.userError "the host throw lost reentrant state or ran the suffix")
  | _, _ => throw (IO.userError "the moved graph reached the wrong retained-reply outcome")

private def checkStrictWorld (graph moved : GraphState) {ops : List Operation}
    (accepted : applyAll (·.apply · []) graph ops = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let reached ← reachRegistration graph throwReply
  let _universal := GraphState.applyAll_retainedReplies accepted ordered [] reached.hit
    reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved throwReply reached

private def checkKeepGoingWorld (graph moved : GraphState) {ops : List Operation}
    {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
      ((moved, levels), refused))
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let reached ← reachRegistration graph throwReply
  let _universal := GraphState.applyKeepGoing_retainedReplies run ordered [] reached.hit
    reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved throwReply reached

def test : IO Unit := do
  let graph ← parseGraph
    ("export let live = false; " ++
      "function read(next) { live = next; return localLater; let localLater = false; } " ++
      "const savedRegister = register; const spare = 1; const result = savedRegister(read); " ++
      "export const seen = live; export const observed = observe(live); " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let callbackMove : Operation := .move ⟨graph.entry, "callback.mjs", [0, 1], .exact []⟩
  let savedMove : Operation := .move ⟨graph.entry, "saved.mjs", [2], .exact []⟩
  let strictOps := [callbackMove, savedMove]
  match accepted : applyAll (·.apply · []) graph strictOps with
  | .error refusal => throw (IO.userError (toString refusal))
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkStrictWorld graph moved accepted ordered false
      checkStrictWorld graph moved accepted ordered true
    else throw (IO.userError "the strict operation sequence lost ordered links")

  let refusedMove : Operation := .move ⟨graph.entry, "refused.json", [3], .exact []⟩
  let keepGoingOps := [callbackMove, refusedMove, savedMove]
  let step := leveled (fun state : GraphState => state.layout.strength) (·.apply · [])
  match run : applyKeepGoing step (graph, #[]) keepGoingOps with
  | ((moved, levels), refused) =>
    match refused with
    | [refusal] =>
      unless refusal.operation == 2 && levels.size == 2 do
        throw (IO.userError "keep-going did not retain the two accepted requests around its refusal")
    | _ => throw (IO.userError "keep-going did not record its single refused request")
    let acceptedOps := acceptedOperations keepGoingOps refused
    unless acceptedOps.length == 2 &&
        acceptedOps[0]?.map Operation.targets == some ["callback.mjs"] &&
        acceptedOps[1]?.map Operation.targets == some ["saved.mjs"] &&
        acceptedOps[0]?.map Operation.modules == some [graph.entry] &&
        acceptedOps[1]?.map Operation.modules == some [graph.entry] do
      throw (IO.userError "keep-going did not compose the expected accepted subset")
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkKeepGoingWorld graph moved run ordered false
      checkKeepGoingWorld graph moved run ordered true
    else throw (IO.userError "the keep-going accepted subset lost ordered links")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test

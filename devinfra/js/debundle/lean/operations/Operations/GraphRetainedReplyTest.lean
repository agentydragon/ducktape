module

import Operations.GraphRetainedReply
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private def replyWorld (throwReply : Bool) : World where
  σ := Option (Nat × Bool)
  init := none
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "register", state => some (.identity "register", state)
    | _, _ => none
  talk := fun
    | .host "register" _ [.handle k] false, _ =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], some (k, false))
    | .value (.prim (.bool _)), state => (.done (.prim (.bool true)), state)
    | .threw _, some (k, _) =>
      if throwReply then (.throw (.prim (.str "registration failed")), some (k, true))
      else (.done (.prim (.bool true)), some (k, true))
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
        have hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 rest)
            { state with region := site.id + 1 } := by
          obtain ⟨env, x, f, arg, callShape, suspended⟩ :=
            suspend_checked (dispatch := callFn) (n := 96) prefixRun checked rest
          refine ⟨linked, pre, env, x, .var f, [.var arg], rest, root, ?_, suspended⟩
          change executableUnits linked = _
          rw [cut, callShape]
        return ⟨site, rest, { state with region := site.id + 1 }, hit⟩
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

private def checkWorld (graph moved : GraphState) (accepted : graph.apply
    (.move ⟨graph.entry, "callback.mjs", [0, 1], .exact []⟩) [] = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let original ← IO.ofExcept graph.originalLink
  let world := replyWorld throwReply
  let linked := original.link.forWorld world []
  let output := moved.layout.installed
  if root : linked.ready.region = 0 then
    let reached ← findRegistration linked root [] linked.ready rfl (executableUnits linked) rfl
    if reached.suffix.isEmpty then throw (IO.userError "the reached host call has no suffix")
    let site := reached.site
    match argument : site.argument with
    | .obj a =>
      if callee : site.callee = .host "register" then
        if route : hostFallback reached.atCall "register" a then
          match atObj : reached.atCall.objAt a with
          | none => throw (IO.userError "the callback object was not live")
          | some _ =>
            let _general := GraphState.apply_retainedReplies accepted ordered reached.hit callee argument route atObj
            let actual := runProgram world [] 100 output
            let movedLink ← IO.ofExcept (checkLink output)
            let movedLinked := movedLink.forWorld world []
            let some (_, cells) := movedLinked.linked.find? (fun (m, _) => m.name == output.entry)
              | throw (IO.userError "missing moved entry")
            let some live := cells.vars.lookup "live" | throw (IO.userError "missing live binding")
            let some seen := cells.vars.lookup "seen" | throw (IO.userError "missing suffix binding")
            match throwReply, actual with
            | false, .throw (.str "normal reply") final =>
              unless final.world.state.isSome && !final.world.handed.isEmpty do
                throw (IO.userError "the normal reply lost the retained host state")
              unless final.cellAt live == some ⟨some (.bool true), true⟩ &&
                  final.cellAt seen == some ⟨some (.bool true), false⟩ &&
                  final.cellAt site.result == some ⟨some (.bool true), false⟩ do
                throw (IO.userError "normal reentry lost its live write, TDZ continuation, or suffix")
              let mutant := changedFalseBranch output
              let changed := runProgram world [] 100 mutant
              match changed with
              | .throw (.str "normal reply") next =>
                unless next.world.state.isSome && !next.world.handed.isEmpty &&
                    next.cellAt live == final.cellAt live && next.cellAt seen == final.cellAt seen do
                  throw (IO.userError "the unobserved false-branch edit changed the actual dialogue")
              | _ => throw (IO.userError "the unobserved false-branch edit changed the ending")
              match checkMoveSchedule [] graph.installed mutant true with
              | .error _ => pure ()
              | .ok _ => throw (IO.userError "the checked move accepted the changed false branch")
            | true, .throw (.str "registration failed") final =>
              unless final.world.state.map Prod.snd == some true &&
                  final.cellAt live == some ⟨some (.bool true), true⟩ &&
                  final.cellAt seen == some ⟨none, false⟩ &&
                  final.cellAt site.result == some ⟨none, false⟩ do
                throw (IO.userError "the host throw lost reentrant state or ran the suffix")
            | _, _ => throw (IO.userError "the moved graph reached the wrong retained-reply outcome")
        else throw (IO.userError "the registration did not take the retained host route")
      else throw (IO.userError "the reached initializer was not register(callback)")
    | _ => throw (IO.userError "the reached initializer did not pass a callback object")
  else throw (IO.userError "the source graph did not link at its root")

def test : IO Unit := do
  let graph ← parseGraph
    ("let live = false; " ++
      "function read(next) { live = next; return localLater; let localLater = false; } " ++
      "const savedRegister = register; const result = savedRegister(read); " ++
      "const seen = live; " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let op : Operation := .move ⟨graph.entry, "callback.mjs", [0, 1], .exact []⟩
  match accepted : graph.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkWorld graph moved accepted ordered false
      checkWorld graph moved accepted ordered true
    else throw (IO.userError "the checked move did not establish ordered links")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test

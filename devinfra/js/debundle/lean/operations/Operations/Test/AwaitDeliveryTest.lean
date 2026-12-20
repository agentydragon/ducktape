module

import Operations.AwaitDelivery
import Operations.Graph
import Operations.Graph.Trace
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AwaitDelivery

private inductive Phase where
  | start
  | registered (slot : Nat)
  | calling (slot : Nat)
  | answered (slot : Nat)
  | reported (slot : Nat) (value : Primitive)

private abbrev host (answer : Request) : World where
  σ := Phase
  init := .start
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, .start =>
      (.done (.prim .undef), .registered k)
    | .host "decide" (.prim .undef) [.prim (.num 7)] false, .registered k =>
      (.call (.handle k) (.prim .undef) [.prim (.num 7)], .calling k)
    | .value (.prim (.num 7)), .calling k => (answer, .answered k)
    | .host "report" (.prim .undef) [.prim v] false, .answered k =>
      (.done (.prim .undef), .reported k v)
    | _, s => (.unknown "unexpected interaction", s)

private def projection (answer : Request) : Projection (host answer) where
  answered := fun | .answered k => some k | _ => none
  reported := fun | .reported k v => some (k, v.val) | _ => none

private def graph : IO GraphState := do
  let text := "const grant = 7; let live = 0; const deny = 2; " ++
    "function receive(next) { live = next; return live; } " ++
    "async function observe() { await 0; report(live); } " ++
    "const registered = register(receive); const watch = observe(); " ++
    "const permitted = decide(grant); if (!permitted) receive(deny); " ++
    "export {registered, watch, live as current, receive as send};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] "entry.mjs" input)

public def main : IO Unit := do
  let original ← graph
  let ops := [Operation.move ⟨"entry.mjs", "cell.mjs", [1, 3], .exact []⟩,
    .rename ⟨"cell.mjs", "receive", "deliver"⟩]
  let state ← IO.ofExcept ((applyAll (·.apply · []) original ops).mapError toString)
  let p := state.installed
  let d := state.startupDisplay
  let fuel := 256
  let grant := Request.done (.prim (.bool true))
  let deny := Request.done (.prim (.bool false))
  let refuse := Request.throw (.prim (.str "refused"))
  let run := fun n r err v => checkPair (host r) d n p state.layout.installed (projection r) err v
  let _ ← IO.ofExcept (run fuel grant none (.num 7))
  let _ ← IO.ofExcept (run fuel deny none (.num 2))
  let _ ← IO.ofExcept (run fuel refuse (some (.str "refused")) (.num 7))
  unless run fuel deny none (.num 7) matches .error _ do throw (IO.userError "missed denial write")
  unless run fuel refuse none (.num 7) matches .error _ do throw (IO.userError "drained refusal")
  unless run fuel (.unknown "no decision") none (.num 7) matches .error _ do throw (IO.userError "accepted unknown")
  unless run 0 grant none (.num 7) matches .error _ do throw (IO.userError "accepted matching exhaustion")
  let .ok () s := beforeJobs (host grant) d fuel p | throw (IO.userError "missing checkpoint")
  let view := projection grant
  let ⟨i, _⟩ ← IO.ofExcept (linkedIds p view s)
  let verify := checkAt fuel view (.num 7) i
  unless verify { s with jobs := #[] } matches .error _ do throw (IO.userError "accepted lost observer")
  -- The saved expression discards the value of await. Substituting a
  -- different argument produces the same report but changes the job.
  let changed := Job.reaction .fulfill none (some (.obj i.handler)) (.num 1)
  let wrongHead := { s with jobs := #[changed] }
  let .ok (some (actual, _)) reported := Machine.stepJob fuel wrongHead
    | throw (IO.userError "substituted reaction did not run")
  unless actual == changed && view.reported reported.world.state == some (i.slot, .num 7) do
    throw (IO.userError "substituted argument changed the report")
  unless verify wrongHead matches .error "wrong queue" do
    throw (IO.userError "accepted a different reaction with the same report")
  -- The expected reaction at the front does not justify draining a second job.
  let extra := { s with jobs := #[job i.handler, changed] }
  let .ok (some (first, result)) after := Machine.stepJob fuel extra
    | throw (IO.userError "observer did not run with a queued successor")
  unless first == job i.handler && result.returned.jobs == #[changed] && after.jobs == #[changed] do
    throw (IO.userError "observer consumed or replaced the queued successor")
  unless verify extra matches .error "wrong queue" do
    throw (IO.userError "accepted an extra job at the observer checkpoint")
  let some cb := s.objAt i.callback | throw (IO.userError "missing callback")
  let duplicate := { s with world := { s.world with handed := #[i.callback, i.callback] } }
  if (checkPublic { i with slot := 1 } (.num 7) duplicate).isOk then
    throw (IO.userError "accepted handle that hands back as a different slot")
  let some (.closure f closed self) := cb.code | throw (IO.userError "expected a writer")
  let change := fun code =>
    let heap := s.heap.modify i.callback.region (·.modify i.callback.index fun o => { o with code })
    { s with heap }
  if (checkPublic i (.num 7) (change none)).isOk then
    throw (IO.userError "accepted non-callable callback")
  -- The same address under another name cannot justify the observer's read.
  let renamed := change (some (.closure f { closed with vars := [("other", i.current)] } self))
  unless verify renamed matches .error "different writer cell" do
    throw (IO.userError "accepted wrong saved name")
  let .ok other copied := alloc cb s | throw (IO.userError "copy failed")
  let swapped := { copied with world := { copied.world with handed := #[other] } }
  unless verify swapped matches .error _ do throw (IO.userError "accepted copied callback")
  let some promise := s.objAt i.promise | throw (IO.userError "missing promise")
  let .ok unrelated copied := alloc promise s | throw (IO.userError "copy failed")
  let bad := copied.assign i.watch (.obj unrelated)
  let ⟨wrong, _⟩ ← IO.ofExcept (linkedIds p view bad)
  unless checkAt fuel view (.num 7) wrong bad matches .error "unrelated promise" do
    throw (IO.userError "accepted another pending promise")

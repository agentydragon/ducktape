module

public import CoreJS.Runtime.Dispatch
public import Checker.Startup.Deployment

public section

/-! The own React markers observed on the root element and document at the
synchronous return from the page's entry module. -/

open CoreJS Debundle.Checker

namespace PageStartup.ReactRoot

/-- React derives this key from its first Math.random sample. Use the exact
Number.toString(36) spelling captured by the browser fixture. -/
def reactContainerKey (replay : StartupReplay) : Option String := do
  let bits ← replay.random[0]?
  let spelling ← replay.format? bits 36
  return "__reactContainer$" ++ (spelling.drop 2).toString

/-- React derives this key from its second Math.random sample. -/
def reactListeningKey (replay : StartupReplay) : Option String := do
  let bits ← replay.random[1]?
  let spelling ← replay.format? bits 36
  return "_reactListening" ++ (spelling.drop 2).toString

def expandos (replay : StartupReplay) : List Startup.Expando :=
  (reactContainerKey replay).toList.map (fun key => ⟨"root", key, .handle⟩) ++
    (reactListeningKey replay).toList.flatMap (fun key =>
      [⟨"root", key, .primitive⟩, ⟨"document", key, .primitive⟩])

def containerObject (replay : StartupReplay) (s : Startup.State) : Bool :=
  (reactContainerKey replay).any fun key =>
    match s.expando? "root" key with
    | some (.handle _ callable) => !callable
    | _ => false

end PageStartup.ReactRoot

end

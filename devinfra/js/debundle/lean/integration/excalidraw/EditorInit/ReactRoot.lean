module

public import EditorInit.Deployment
public import EsmSplit.CoreJS.Runtime

public section

/-! The own React markers observed on the root element and document at the
synchronous return from the pinned editor entry. -/

open CoreJS

namespace EditorInit.ReactRoot

/-- React derives this key from its first Math.random sample. Use the exact
Number.toString(36) spelling captured by the browser deployment. -/
def reactContainerKey (deployment : Deployment) : Option String := do
  let bits ← deployment.random[0]?
  let spelling ← deployment.toStartupReplay.format? bits 36
  return "__reactContainer$" ++ (spelling.drop 2).toString

/-- React derives this key from its second Math.random sample. -/
def reactListeningKey (deployment : Deployment) : Option String := do
  let bits ← deployment.random[1]?
  let spelling ← deployment.toStartupReplay.format? bits 36
  return "_reactListening" ++ (spelling.drop 2).toString

def expandos (deployment : Deployment) : List Startup.Expando :=
  (reactContainerKey deployment).toList.map (fun key => ⟨"root", key, .handle⟩) ++
    (reactListeningKey deployment).toList.flatMap (fun key =>
      [⟨"root", key, .primitive⟩, ⟨"document", key, .primitive⟩])

def containerObject (deployment : Deployment) (s : Startup.State) : Bool :=
  (reactContainerKey deployment).any fun key =>
    match s.expando? "root" key with
    | some (.handle _) => !(s.callableExpandos.contains ("root", key))
    | _ => false

def listening (deployment : Deployment) (s : Startup.State) (owner : String) : Bool :=
  (reactListeningKey deployment).any fun key =>
    match s.expando? owner key with
    | some (.prim (.bool true)) => true
    | _ => false

end EditorInit.ReactRoot

end

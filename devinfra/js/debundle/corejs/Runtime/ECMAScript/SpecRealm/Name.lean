module

public import CoreJS.Value.IntrinsicName
public import CoreJS.Runtime.ECMAScript.SpecRealm.Table

@[expose] public section

namespace CoreJS.SpecRealm

def isIntrinsic (name : String) : Bool :=
  objects.any (·.id == name)

/-- What the host calls the value that `path`, such as `Object.assign`, reaches in an untouched realm: the name of an
intrinsic, or else the path itself. -/
def hostName (path : String) : HostIdentity :=
  -- Recordings can supply the table ID directly as well as a JavaScript path.
  if isIntrinsic path then .intrinsic ⟨path⟩ else
  let name := match path.splitOn "." with
    | [owner, "prototype", key] => (IntrinsicIdentity.member (owner ++ ".prototype") key).handle
    | [owner, key] => (IntrinsicIdentity.member owner key).handle
    | _ => (IntrinsicIdentity.ofPath path).handle
  if isIntrinsic name then .intrinsic ⟨name⟩ else .embedder path

end CoreJS.SpecRealm

end

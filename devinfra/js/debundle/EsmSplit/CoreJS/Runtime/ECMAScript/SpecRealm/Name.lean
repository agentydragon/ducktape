module

public import EsmSplit.CoreJS.IntrinsicName
public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Table

@[expose] public section

namespace CoreJS.SpecRealm

def isIntrinsic (name : String) : Bool :=
  objects.any (·.id == name)

/-- What the host calls the value that `path`, such as `Object.assign`, reaches in an untouched realm: the name of an
intrinsic, or else the path itself. -/
def hostName (path : String) : String :=
  let name := match path.splitOn "." with
    | [owner, "prototype", key] => (IntrinsicIdentity.member (owner ++ ".prototype") key).handle
    | [owner, key] => (IntrinsicIdentity.member owner key).handle
    | _ => IntrinsicName.ofPath path
  if isIntrinsic name then name else path

end CoreJS.SpecRealm

end

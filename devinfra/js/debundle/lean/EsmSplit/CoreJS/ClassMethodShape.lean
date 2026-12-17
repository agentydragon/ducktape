module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

namespace CoreJS

/-- Class creation installs ordinary methods whose keys are string literals. A method's
body may contain arbitrary code and capture its class's inner lexical name. -/
def literalMethods : List ClassMember → Bool
  | [] => true
  | .method _ (.str _) f :: rest => !f.self && literalMethods rest
  | _ => false

end CoreJS

end

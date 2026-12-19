module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

namespace CoreJS

/-- The string grammar is shared by nomination and evaluation. Only the
caller supplies evidence for a name: an open candidate accepts any name,
a reached initializer requires a known value, and a closed one accepts none. -/
inductive StringShape (Binding : Name → Type) : Expr → Type where
  | literal (text : JSString) : StringShape Binding (.str text)
  | named {x} (hit : Binding x) : StringShape Binding (.var x)
  | convert {e} (arg : StringShape Binding e) : StringShape Binding (.unary .toString e)
  | append {a b} (left : StringShape Binding a) (right : StringShape Binding b) :
      StringShape Binding (.binary .add a b)

def stringShape? {Binding : Name → Type} (lookup : (x : Name) → Option (Binding x)) : (e : Expr) → Option (StringShape Binding e)
  | .str text => some (.literal text)
  | .var x => (lookup x).map .named
  | .unary .toString e => (stringShape? lookup e).map .convert
  | .binary .add a b => return .append (← stringShape? lookup a) (← stringShape? lookup b)
  | _ => none

abbrev KnownString (known : Name → Option JSString) (x : Name) := {v : JSString // known x = some v}

def knownStringShape? (known : Name → Option JSString) (e : Expr) : Option (StringShape (KnownString known) e) :=
  stringShape? (fun x => (known x).attach) e

end CoreJS

end

module

@[expose] public section

namespace Debundle.Checker.DisplayMove

def verify (p : Prop) [Decidable p] (why : String) : Except String (PLift p) :=
  if h : p then .ok ⟨h⟩ else .error why

def result {α : Type} (x : Except String α) : Except String {y // x = .ok y} :=
  match x with
  | .ok y => .ok ⟨y, rfl⟩
  | .error why => .error why

def inspectValue {α : Type} (x : α) : {y // x = y} := ⟨x, rfl⟩

end Debundle.Checker.DisplayMove

end

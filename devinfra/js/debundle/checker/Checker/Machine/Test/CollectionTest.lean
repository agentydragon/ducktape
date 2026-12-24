module

import Checker.Graph
import Checker.Machine.Collection
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def rows (source : String) : IO (State World.probe × List LinkedUnit) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let linked ← IO.ofExcept (checkLink (← IO.ofExcept (GraphState.init [] file.name input)).installed)
  return (linked.ready,unitsOf linked.linked)

private def expect (what : String) (accepted : Bool) (ps : List HostPromise) (s : State World.probe)
    (u : LinkedUnit) : IO Unit := do
  unless (MachineCollection.complete? ps s u).isSome == accepted do
    throw (IO.userError s!"{what}: expected {if accepted then "completion" else "refusal"}")

private def withoutProperty (a : Addr) (key : PropertyKey) (s : State World.probe) : State World.probe :=
  {s with heap := s.heap.modify a.region (·.modify a.index fun o => {o with props := o.props.filter (·.1 != key)})}

private def withCell (a : Addr) (b : Binding) (s : State World.probe) : State World.probe :=
  {s with cells := s.cells.modify a.region (·.set! a.index b)}

public def main : IO Unit := do
  let both := [HostPromise.typeofRequireUndefined, .ecmascript]
  for c in CollectionKind.all do
    for kind in ["const","let","var"] do
      for arg in ["","[]","null","undefined"] do
        let source := s!"{kind} x = new {c.global}({arg});"
        let (s,us) ← rows source
        let [u] := us | throw (IO.userError "expected one row")
        expect source true [.ecmascript] s u
        expect (source ++ " with an unrelated promise") true both s u
        expect (source ++ " without its binding") false [.typeofRequireUndefined,.nativeArrayIteration] s u
        -- Only a non-nullish iterable reads the adder and the iterator.
        let iterates := arg == "[]"
        expect (source ++ " without its adder") (!iterates) both
          (withoutProperty (collectionProto c) (.str (MachineCollection.adder c)) s) u
        expect (source ++ " without array iteration") (!iterates) both
          (withoutProperty arrayProto arrayIteratorKey s) u
    for source in [s!"const x = new {c.global}([1]);", s!"const x = new {c.global}([], 1);",
        s!"const {c.global} = 1; const x = new {c.global}([]);"] do
      let (s,us) ← rows source
      let some u := us.getLast? | throw (IO.userError "missing row")
      expect source false both s u
  -- PutValue needs a live writable cell. InitializeReferencedBinding does not.
  let (s,us) ← rows "var x = new WeakMap([]);"
  let [u@(id,.decl _ x e,env)] := us | throw (IO.userError "expected one declaration")
  let some dest := env.vars.lookup x | throw (IO.userError "missing cell")
  for (what,cell,accepted) in [("live",(⟨some .undef,true⟩ : Binding),true), ("dead zone",⟨none,true⟩,false),
      ("const",⟨some .undef,false⟩,false)] do
    expect s!"var write to a {what} cell" accepted both (withCell dest cell s) u
  expect "const initialization of an uninitialized cell" true both (withCell dest ⟨none,false⟩ s)
    (id,.decl .const x e,env)

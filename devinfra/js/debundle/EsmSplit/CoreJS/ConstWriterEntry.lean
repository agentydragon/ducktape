module

public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.CellAssignment
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
public import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Machine.MachineCall
import EsmSplit.CoreJS.BindingUpdate

public section

namespace CoreJS.ConstWriterEntry

open LinkedBehavior

/-- Check the actual linked units and the closure installed by hoisting.
The caller must rule out any other top-level statement or import effect. -/
structure Source (p : Program) where
  link : CheckedLink p World.probe []
  initId : Nat
  writerId : Nat
  env : Env
  writerEnv : Env
  x : Name
  n : Float
  m : Float
  label : DisplayName
  self : Bool
  site : Option (Nat × Nat)
  closed : Env
  target : Addr
  binding : Addr
  writable : Bool
  fn : Addr
  obj : Obj
  order : unitsOf link.linked = [
    (initId, .decl .const x (.num n), env),
    (writerId, .funDecl (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site), writerEnv)]
  dest : env.vars.lookup x = some target
  fresh : link.ready.cellAt target = some ⟨none, false⟩
  hoisted : writerEnv.vars.lookup label.spelling = some binding
  live : link.ready.cellAt binding = some ⟨some (.obj fn), writable⟩
  found : link.ready.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site) closed [])
  captures : closed.vars.lookup x = some target
  notArguments : x ≠ "arguments"
  notTarget : x ≠ newTargetName

/-- Only accept an actual linked source with the checked initializer,
hoisted function and capture. A mutable binding or a call before the
initializer cannot receive this evidence. -/
def check? (p : Program) : Option (Source p) := do
  match linked : link p (initialState World.probe p.regions []) with
  | .ok modules ready =>
    let checked : CheckedLink p World.probe [] := ⟨modules, ready, linked⟩
    match order : unitsOf modules with
    | [(i, .decl .const x (.num n), env),
        (j, .funDecl (.mk label .normal self [] [.expr (.assign (.var y) (.num m))] site), writer)] =>
      let .isTrue name := decEq y x | none
      let .isFalse notArgs := decEq x "arguments" | none
      let .isFalse notNew := decEq x newTargetName | none
      let ⟨target, dest⟩ ← (env.vars.lookup x).attach
      let ⟨binding, hoisted⟩ ← (writer.vars.lookup label.spelling).attach
      match fresh : ready.cellAt target, live : ready.cellAt binding with
      | some ⟨none, false⟩, some ⟨some (.obj fn), writable⟩ =>
        let ⟨obj, found⟩ ← (ready.objAt fn).attach
        match plain : obj.proxy, code : obj.code with
        | none, some (.closure f closed []) =>
          let ⟨same⟩ ← SyntaxMatch.funcEq f
            (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site)
          let .isTrue captures := decEq (closed.vars.lookup x) (some target) | none
          return ⟨checked, i, j, env, writer, x, n, m, label, self, site, closed,
            target, binding, writable, fn, obj, by rw [name] at order; exact order,
            dest, fresh, hoisted, live, found, plain, by rw [same] at code; exact code, captures, notArgs, notNew⟩
        | _, _ => none
      | _, _ => none
    | _ => none
  | _ => none

end CoreJS.ConstWriterEntry

end

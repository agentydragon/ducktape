module

import EsmSplit.CoreJS.Transformation.Initializer.LinkedInitializer
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.InitializerCallBody CoreJS.LinkedBehavior

private def log (text : JSString) : Expr := .prim .log [.str text]

private def owners (preThrows : Bool) : Module :=
  let make := Func.mk (.fixed "make") .method false ["arg"]
    [.expr (log "factory"), .ret (.obj [.init (.str "receiver") .this, .init (.str "arg") (.var "arg")])]
  let owner := Stmt.decl .const "owner" (.obj [.method (.str "make") make])
  { name := "owners.mjs", imports := [],
    body := [(0, owner), (1, .decl .const "otherOwner" (.var "owner")),
      (2, if preThrows then .throw (.str "early") else .expr (log "prefix"))],
    exports := [("owner", "owner"), ("otherOwner", "otherOwner")] }

private def sourceModule (initial : Expr) : Module :=
  { name := "entry.mjs", imports := [⟨"owners.mjs", [("owner", "owner")]⟩],
    body := [(3, .expr (log "middle")), (7, .decl .const "result" initial),
      (9, .expr (log "suffix"))],
    exports := [("result", "result")] }

private def original (initial : Expr) (preThrows : Bool := false) : Program :=
  ⟨"entry.mjs", [sourceModule initial, owners preThrows]⟩

private def split (initial : Expr) (preThrows : Bool := false) (selectedOwner : Name := "owner")
    (exportHelper : Bool := false) (helperId : Nat := 5) : Program :=
  let entry := sourceModule (.call (.var "initialize") [])
  let provider : Module := {
    name := "initializer.mjs", imports := [⟨"owners.mjs", [(selectedOwner, "owner")]⟩],
    body := [(helperId, .decl .const "initialize"
      (.func (.mk (.fixed "initialize") .arrow false [] [.ret initial])))],
    exports := [("initialize", "initialize")] }
  let entry :=
    { entry with
      imports := entry.imports ++ [⟨provider.name, [("initialize", "initialize")]⟩],
      exports := entry.exports ++ (if exportHelper then [("initialize", "initialize")] else []) }
  ⟨entry.name, [entry, provider, owners preThrows]⟩

private def require (yes : Bool) (why : String) : IO Unit :=
  unless yes do throw (IO.userError why)

private def checked (source candidate : Program) (helperId : Nat := 5)
    (originalPaths := ["entry.mjs", "owners.mjs"]) : IO Bool := do
  let pair ← IO.ofExcept (checkProbePair source candidate)
  return (checkLinkedInitializer? pair originalPaths helperId 7).isSome

private def effect : Expr :=
  .callMethod (.var "owner") (.str "make") [.seq (log "argument") (.obj [])]

private def sameVisible (a b : State World.probe) : Bool :=
  (StateMatch.probe a (b.put 6 #[] #[])).isSome

private def normal : IO Unit := do
  let source := original effect
  let candidate := split effect
  require (← checked source candidate) "the linked extraction was refused"
  let previousOwner : Module := ⟨"initializer.mjs", [], [], []⟩
  let previousEntry := sourceModule effect
  let previousSplit : Program :=
    ⟨previousEntry.name, [{ previousEntry with imports := previousEntry.imports ++ [⟨previousOwner.name, []⟩] },
      previousOwner, owners false]⟩
  require (← checked previousSplit candidate) "a generated owner could not acquire a private helper export"
  require (← checked previousSplit candidate (originalPaths := ["entry.mjs", "owners.mjs", "initializer.mjs"])).not
    "accepted a helper export from a declared original module"
  let .ok () sb := Machine.runProgram World.probe [] 64 source | throw (IO.userError "source did not complete")
  let .ok () sc := Machine.runProgram World.probe [] 68 candidate | throw (IO.userError "candidate did not complete")
  require (sb.out == #["prefix", "middle", "argument", "factory", "suffix"]) "effects ran at the wrong site"
  require (sameVisible sb sc) "the visible result or allocation addresses changed"
  require (StateMatch.probe sb sc).isNone "the new row unexpectedly vanished from the full state"
  require (← checked source (split effect (selectedOwner := "otherOwner"))).not
    "accepted a different live cell holding the same receiver"
  require (← checked source (split effect (exportHelper := true))).not
    "accepted a new public helper export"
  require (← checked source (split effect (helperId := 11)) 11).not
    "accepted a fresh row outside the original linked state"

private def earlyThrow : IO Unit := do
  let source := original effect true
  let candidate := split effect true
  require (← checked source candidate) "the checked schedule refused an early throw"
  let .throw a sb := Machine.runProgram World.probe [] 64 source | throw (IO.userError "source did not throw")
  let .throw b sc := Machine.runProgram World.probe [] 68 candidate | throw (IO.userError "candidate did not throw")
  require (a == .str "early" && a == b && sameVisible sb sc) "the candidate changed the prefix throw"
  require ((sc.cellAt ⟨6, 0⟩).bind (·.value)).isNone "the helper ran after the prefix threw"

private def throwsAtSite : IO Unit := do
  let initial := Expr.call
    (.func (.mk (.fixed "throws") .arrow false [] [.expr (log "argument"), .throw (.str "site")])) []
  let source := original initial
  let candidate := split initial
  require (← checked source candidate) "the checked schedule refused a throwing initializer"
  let .throw a sb := Machine.runProgram World.probe [] 64 source | throw (IO.userError "source did not throw")
  let .throw b sc := Machine.runProgram World.probe [] 68 candidate | throw (IO.userError "candidate did not throw")
  require (a == .str "site" && a == b && sameVisible sb sc) "the candidate changed the initializer throw"
  require (sc.region == 8 && sc.out == #["prefix", "middle", "argument"])
    "throw moved from its original region or ran the suffix"
  require ((sc.cellAt ⟨8, 0⟩).bind (·.value)).isNone "throwing initialized the result cell"

private def stopsAtSite : IO Unit := do
  let initial := Expr.call (.host "factory") [.seq (log "argument") (.obj [])]
  let source := original initial
  let candidate := split initial
  require (← checked source candidate) "the checked schedule refused a stopped host call"
  let .unknown a sb := Machine.runProgram World.probe [] 64 source | throw (IO.userError "source did not stop")
  let .unknown b sc := Machine.runProgram World.probe [] 68 candidate | throw (IO.userError "candidate did not stop")
  require (a == b && sameVisible sb sc && sc.world.handed == #[⟨8, 0⟩])
    "the candidate changed the host stop, argument identity or visible state"
  require ((sc.cellAt ⟨8, 0⟩).bind (·.value)).isNone "stopping initialized the result cell"

public def main : IO Unit := do
  normal
  earlyThrow
  throwsAtSite
  stopsAtSite

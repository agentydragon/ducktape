module

public import Checker.Machine.Footprint.Known

public section

/-! Which lines of the spec's `host` section would let the checker follow the
statements that a refusal names.

This only serves the explanation. The lines are guesses about the host that the
author has to confirm, and the move may still be refused for another reason. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior Footprint

/-- Entries of the `host` section: the whole `builtins` list if it has to
change, and names to add as `globals.X: absent`. -/
structure HostLines where
  builtins : List String := []
  absent : List Name := []
  deriving BEq, Repr

def HostLines.text (lines : HostLines) : String :=
  " and ".intercalate <|
    (if lines.builtins.isEmpty then [] else [s!"`builtins: [{", ".intercalate lines.builtins}]`"]) ++
    if lines.absent.isEmpty then [] else [s!"`globals: \{ {", ".intercalate (lines.absent.map (· ++ ": absent"))} }`"]

/-- What running statements up to the last target takes. -/
private inductive Walk where
  /-- Every target was followed. These globals were assumed absent. -/
  | done (absent : List Name)
  | stuck (s : State World.probe) (us : List LinkedUnit) (targets : List Nat)
  /-- The model throws, so no later statement runs. -/
  | threw

private def walk (answers : Answers) (s : State World.probe) (us : List LinkedUnit) (targets : List Nat)
    (absent : List Name := []) : Walk :=
  match us with
  | [] => .done absent
  | u :: us =>
    if targets.isEmpty then .done absent else
    match summary? answers s u with
    | none => .stuck s (u :: us) targets
    | some y =>
      if y.throws then .threw else
        walk answers { runAll y.edits s with region := 0 } us (targets.filter (· != u.id))
          (y.needs.foldl (fun names => fun | .answer (.typeof x .undefined) => names.insert x | _ => names) absent)

/-- Whether a listed built-in or the Window has a global `name`. -/
private def present (ps : List HostPromise) (name : Name) : Bool :=
  let facts := HostPromise.premisesFor (.ecmascript :: .ecmascriptGlobal :: ps)
  (facts.refs.lookup (.binding name)).isSome || (facts.typeofBindings.lookup name).any (· != .undefined) ||
    (HostPromise.absentGlobalProperty name).toOption.isNone

/-- The smallest addition that lets the checker follow the original order up to
the last of `targets`. -/
def missingLines? (ps : List HostPromise) (ready : State World.probe) (us : List LinkedUnit) (targets : List Nat) :
    Option HostLines := do
  let .stuck s us targets := walk (promisedAnswers ps) ready us targets | none
  let given := (if ps.contains .ecmascript then ["ecmascript"] else []) ++
    if ps.contains .windowStartup then ["window"] else []
  let absentNow := ps.filterMap fun
    | .observations _ { typeofBindings := [(name, .undefined)], .. } => some name
    | _ => none
  let others := ps.filter fun
    | .observations .. | .intrinsic _ => false
    | _ => true
  -- One line before two, and the built-ins of the language before those of a page.
  let bases := [given, ["ecmascript"], ["ecmascript", "window"]].filter (fun base => given.all base.contains) |>.eraseDups
  let try? (base : List String) (guess : Bool) : Option HostLines := do
    let builtins := if base = given then [] else base
    let start ← (HostPromise.startFacts base absentNow).toOption
    let known := promisedAnswers (others ++ start)
    let answers := if !guess then known else
      { known with typeof := fun x => (known.typeof x).orElse fun _ => if present start x then none else some .undefined }
    let .done absent := walk answers s us targets | none
    return { builtins, absent := absent.filter (!absentNow.contains ·) }
  (bases.findSome? (try? · false)) <|> bases.findSome? (try? · true)

end Debundle.Checker.Relational

end

module

public import EsmSplit.CoreJS.ConstWriterBridge

@[expose] public section

namespace CoreJS.ConstWriterLowering

open ConstWriterEntry LinkedBehavior

/-- Inspect the entire input, including modules outside the execution order.
An entry that just reexports a co-moved pair contributes no body. -/
def bodies (p : Program) :=
  p.modules.filterMap fun m => if m.body.isEmpty then none else some m.body

/-- Both forms keep the original identities, function name and source site. -/
def rows {p : Program} (h : Source p) (target : Target) : List (Nat × Stmt) :=
  [(h.initId, .decl .const h.x (.num h.n)),
   (h.writerId, .funDecl (.mk h.label .normal h.self []
      [.expr (.assign target (.num h.m))] h.site))]

def normalized {p : Program} (src : Source p) : Program :=
  {p with modules := p.modules.map fun m =>
    if m.body.isEmpty then m else {m with body := rows src (.frozen src.x)}}

/-- The actual linked source supplies both the initialized address and the
captured address. Check the *unlinked* bodies too: a hidden third unit or a
writer in a different module must not acquire this local representation. -/
structure Local (p : Program) where
  source : Source p
  exactBody : bodies p = [rows source (.var source.x)]
  bridge : Bridge source (normalized source)

def check? (p : Program) : Option (Local p) := do
  -- Avoid linking unrelated programs or an already frozen import.
  let [[(_, .decl .const _ (.num _)),
        (_, .funDecl (.mk _ .normal _ [] [.expr (.assign (.var _) (.num _))] _))]] := bodies p
    | none
  let h ← ConstWriterEntry.check? p
  let ⟨same⟩ ← SyntaxMatch.listEq (SyntaxMatch.listEq SyntaxMatch.unitEq)
    (bodies p) [rows h (.var h.x)]
  return ⟨h, same, ← bridge? h (normalized h)⟩

def Local.program {p : Program} (h : Local p) : Program := normalized h.source

/-- Run separately on each raw decode. Failure keeps the original targets
(in particular any early local assignment still goes through writeVar). -/
def lower (p : Program) : Program :=
  match check? p with
  | none => p
  | some h => h.program

end CoreJS.ConstWriterLowering

end

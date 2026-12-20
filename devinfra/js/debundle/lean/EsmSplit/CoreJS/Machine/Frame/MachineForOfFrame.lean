module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.StatementFrame

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

section
variable (away : Away r R A) (h : Hooks W) (framed : CallFramed G r R cells A h.call)
  (objectRoot : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
  (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (arrayIteratorRoot : A (.obj arrayIteratorProto))
  (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
  (cursor : IteratorCursor) (safe : cursor.Safe A)

include away framed objectRoot arrayRoot intrinsic safe

/-- A successful yield installs a guard for the successor cursor before binding.
Exhaustion returns normally; a failing iterator step never installs this guard. -/
theorem enterForOfNext_reachFrame :
    ReachFrame G r R cells A (fun c => c = (.ret (.flow .normal), []) ∨
      ∃ v next, SafeVal A v ∧ IteratorCursor.Safe A next ∧
        c = (.forOfTurn env kind pattern body v, [.forOfTurn env kind pattern body next]))
      (enter h (.forOfNext env kind pattern body cursor)) := by
  simp only [enter]
  apply (iteratorStep_reachFrame away h.call framed objectRoot arrayRoot intrinsic cursor true safe).bind
  intro result ok
  cases result with
  | none => exact reachFrame_pure r R cells A _ (.inl rfl)
  | some pair =>
    obtain ⟨value, next⟩ := pair
    exact reachFrame_pure r R cells A _ (.inr ⟨value, next, ok.1, ok.2, rfl⟩)

include arrayIteratorRoot

/-- Unlabeled continue and normal completion take another turn. Every other
jump closes the iterator, converting only the local break to normal. -/
theorem resumeForOfTurn_reachFrame (flow : Flow) :
    ReachFrame G r R cells A (fun c => c = (match flow with
      | .normal | .cont => (.forOfNext env kind pattern body cursor, [])
      | .brk => (.ret (.flow .normal), [])
      | jump => (.ret (.flow jump), [])))
      (resume h (.flow flow) (.forOfTurn env kind pattern body cursor)) := by
  have close (jump : Flow) :
      ReachFrame G r R cells A (fun c => c = (.ret (.flow jump), []))
        (do give (.flow (← iteratorClose h.call cursor (.ok jump)))) := by
    apply (iteratorClose_reachFrame (P := fun f => f = jump) away h.call framed objectRoot arrayRoot
      intrinsic arrayIteratorRoot cursor safe (.ok jump) rfl).bind
    rintro _ rfl
    exact reachFrame_pure r R cells A _ rfl
  cases flow with
  | normal | cont => exact reachFrame_pure r R cells A _ rfl
  | brk => exact close .normal
  | ret v => exact close (.ret v)
  | breakTo label => exact close (.breakTo label)
  | continueTo label => exact close (.continueTo label)

/-- A throw from the binding or body closes the iterator. No normal result
escapes through this guard, even when the iterator's return method fails. -/
theorem unwindForOfTurn_reachFrame (v : Val) (ok : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => False)
      (unwind h v (.forOfTurn env kind pattern body cursor)) := by
  simp only [unwind]
  apply (iteratorClose_reachFrame (α := Flow) (P := fun _ => False) away h.call framed objectRoot
    arrayRoot intrinsic arrayIteratorRoot cursor safe (.error v) ok).bind
  intro _ impossible
  contradiction

end

end CoreJS.Machine

end

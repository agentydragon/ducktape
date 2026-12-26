module

public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.StringReplace

variable {W : World}

@[expose] def Absent (s : State W) : Prop :=
  (∃ o, s.objAt SpecRealm.stringPrototype = some o ∧ o.proto = some objectProto ∧ o.integerView = none ∧
    o.proxy = none ∧ o.props.lookup (.symbol (.wellKnown .replace)) = none) ∧
  s.RootOwnAbsent (.symbol (.wellKnown .replace))

theorem unhooked_iff (s : State W) : unhooked s = true ↔ Absent s := by
  cases found : s.objAt SpecRealm.stringPrototype <;> cases root : s.objAt objectProto <;>
    simp [unhooked, Absent, State.RootOwnAbsent, found, root, and_assoc]

/-- Primitive receiver and two primitive strings are sufficient for the
ordinary dispatcher to consult the current heap without a world call. -/
theorem direct (s : State W) (n : Nat) (text search replacement : JSString) :
    Machine.call (n + 1) (.host "%String.prototype.replace%") (.str text) [.str search, .str replacement] s =
      run text search replacement s := by
  rfl

theorem exact_result (s : State W) (n : Nat) (text search replacement result : JSString) (t : State W) :
    Machine.call (n + 1) (.host "%String.prototype.replace%") (.str text) [.str search, .str replacement] s =
      .ok (.str result) t ↔
    Absent s ∧ replace text search replacement = some result ∧ s = t := by
  rw [direct, ← unhooked_iff]
  cases guard : unhooked s <;> cases answer : replace text search replacement <;>
    simp [run, guard, answer]

/-- The ordinary state dispatcher makes exactly the choice described by
the live RegExp guard. The object argument rules out a primitive world step.
A refusal hands off the full argument list to the caller's conversation;
only a successful global replacement attempts the lastIndex write. -/
theorem regexp_dispatch {s : State W} {a : Addr} {obj proto : Obj}
    (found : s.objAt a = some obj) (plain : obj.proxy = none)
    (root : s.objAt regexpProto = some proto) (ordinary : proto.proxy = none)
    (body : Nat → List (Option Addr) → Told → M W Val) (text replacement : JSString) (rest : List Val) :
    hostInvoke (fun run => run) body "%String.prototype.replace%" (.str text)
      (.obj a :: .str replacement :: rest) s =
      match guardedWordReplacement obj proto text replacement with
      | some (true, result) => (writeObj a id >>= fun _ => pure (Val.str result)) s
      | some (false, result) => .ok (.str result) s
      | none => (do
          let receiver ← toW (.str text)
          let args ← (Val.obj a :: .str replacement :: rest).mapM toW
          body hostCode [] (.host "%String.prototype.replace%" receiver args false)) s := by
  let args := Val.obj a :: .str replacement :: rest
  have primitive : worldArgs "%String.prototype.replace%" (.str text) args = none := by
    unfold worldArgs
    cases worldFunction "%String.prototype.replace%" with
    | none => rfl
    | some method => cases method <;> rfl
  have other : "%String.prototype.replace%".startsWith "get %TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have answered : hostAnswers s "%String.prototype.replace%" (.str text) args =
      (guardedWordReplacement obj proto text replacement).isSome := by
    unfold hostAnswers
    rw [other, primitive]
    simp only [args, regexpWordReplacement?, found, root]
    cases guardedWordReplacement obj proto text replacement <;> rfl
  change (if hostAnswers s "%String.prototype.replace%" (.str text) args then
      hostCallWith "%String.prototype.replace%" (.str text) args
        (regexpWordReplacement? s "%String.prototype.replace%" (.str text) args)
    else (do
      let receiver ← toW (.str text)
      let inputs ← args.mapM toW
      body hostCode [] (.host "%String.prototype.replace%" receiver inputs false))) s = _
  rw [answered]
  have prepared : regexpWordReplacement? s "%String.prototype.replace%" (.str text) args =
      guardedWordReplacement obj proto text replacement := by
    simp only [args, regexpWordReplacement?, found, root]
    rfl
  rw [prepared]
  cases guard : guardedWordReplacement obj proto text replacement with
  | none => rfl
  | some pair =>
    have notGetter : "%String.prototype.replace%".dropPrefix? "get %TypedArray.prototype." = none := by
      rw [String.dropPrefix?_eq_dropPrefix?_toSlice, String.Slice.dropPrefix?_eq_none_iff,
        String.startsWith_toSlice, other]
    change hostCallRemaining "%String.prototype.replace%" (.str text) args (some pair) s = _
    simp only [hostCallRemaining, notGetter]
    change regexpWordReplace (.obj a) (some pair) s = _
    simp only [regexpWordReplace, M.bind_apply, getNonProxyObj, found, plain, root, ordinary,
      Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rcases pair with ⟨_ | _, result⟩ <;> rfl

end CoreJS.StringReplace

end

module

public import Operations.MachineScopeStatements

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine

variable {w : World} {e e' : Env} {k l : List Frame} {init : List Stmt} {test update : Expr} {body : Stmt}

/-- Both pre- and post-tests use ToBoolean. A false test finishes
normally. A true test starts the body or proceeds to the update. -/
private theorem condition (ret : ReturnsFlow w k l) (ht : ScopedAt test)
    (agree : Agree test.free e e') (frame : Env → Frame) (yes : Env → M w Next)
    (value : ∀ env stack m v,
      (Machine.run true (m+1) (.ret (.val v), frame env :: stack) : M w Ret) =
        advance stack m (do
          if ← lift (toBoolean v w.hostObject) then yes env else give (.flow .normal)))
    (raised : ∀ env stack m v,
      (Machine.run true (m+1) (.raise v, frame env :: stack) : M w Ret) =
        Machine.run true m (.raise v, stack))
    (n : Nat) (onTrue : ∀ m < n, advance k m (yes e) = advance l m (yes e')) :
    (Machine.run true n (.expr e test, frame e :: k) : M w Ret) =
      Machine.run true n (.expr e' test, frame e' :: l) := by
  apply ht agree
  · intro m hm v
    cases m with
    | zero => rfl
    | succ m =>
      rw [value, value]
      apply advanceBind (ret.raised m) rfl
      intro choice
      cases choice with
      | true => exact onTrue m hm
      | false => exact ret.flow m .normal
  · intro m _ v
    cases m with
    | zero => rfl
    | succ m => rw [raised, raised, ret.raised]

/-- [ForBodyEvaluation](https://tc39.es/ecma262/#sec-forbodyevaluation)
and the CoreJS post-test variant. Each recursive call has fewer steps,
even for a body that never terminates normally. Normal and continue
copy the current bindings before the update. A break exits the loop,
and other abrupt completions bypass both the copy and the update. -/
private theorem turns (ret : ReturnsFlow w k l) (ht : ScopedAt test) (hu : ScopedAt update)
    (hb : ScopedStmt body) (fresh : List Name) (post : Bool)
    (agree : Agree (fresh ++ (test.free ++ (update.free ++ body.free))) e e') (n : Nat) :
    (Machine.run true n (.loop e fresh test update body post, k) : M w Ret) =
      Machine.run true n (.loop e' fresh test update body post, l) := by
  induction n using Nat.strongRecOn generalizing e e' with
  | ind n ih =>
    cases n with
    | zero => rfl
    | succ n =>
      have atTest : Agree test.free e e' := agree.mono fun x hx => by simp [hx]
      have advanceTurn (i : Nat) (hi : i ≤ n) :
          advance (w := w) k i (loopAdvance e fresh test update body post) =
            advance l i (loopAdvance e' fresh test update body post) := by
        refine ret.enter (copyBindings e fresh) (copyBindings e' fresh)
          (fun env => (.expr env update, [.loopUpdate env fresh test update body post])) i ?_
        refine copyBindings_congr fresh agree (fun x hx => List.mem_append_left _ hx)
          fun env env' inner => congrArg pure ?_
        apply hu (inner.mono fun x hx => by simp [hx])
          (k := .loopUpdate env fresh test update body post :: k)
          (l := .loopUpdate env' fresh test update body post :: l) i
        · intro j hj v
          cases j with
          | zero => rfl
          | succ j => exact ih j (by omega) inner
        · intro j _ err
          cases j with
          | zero => rfl
          | succ j => exact ret.raised j err
      have runBody (i : Nat) (hi : i ≤ n) :
          (Machine.run true i (.stmt e body, .loopBody e fresh test update body post :: k) : M w Ret) =
            Machine.run true i (.stmt e' body, .loopBody e' fresh test update body post :: l) := by
        apply hb.bounded (agree.mono fun x hx => by simp [hx])
        · intro j hj f
          cases j with
          | zero => rfl
          | succ j =>
            cases f with
            | normal | cont =>
              cases post with
              | false => exact advanceTurn j (by omega)
              | true =>
                exact condition ret ht atTest (fun env => .loopPostTest env fresh test update body true)
                  (fun env => loopAdvance env fresh test update body true) (fun _ _ _ _ => rfl)
                  (fun _ _ _ _ => rfl) j (fun m hm => advanceTurn m (by omega))
            | brk => exact ret.flow j .normal
            | ret v => exact ret.flow j (.ret v)
            | breakTo label => exact ret.flow j (.breakTo label)
            | continueTo label => exact ret.flow j (.continueTo label)
        · intro j _ err
          cases j with
          | zero => rfl
          | succ j => exact ret.raised j err
      cases post with
      | true => exact runBody n (Nat.le_refl _)
      | false =>
        exact condition ret ht atTest (fun env => .loopTest env fresh test update body false)
          (fun env => pure (.stmt env body, [.loopBody env fresh test update body false]))
          (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n (fun m hm => runBody m (Nat.le_of_lt hm))

/-- [The for Statement](https://tc39.es/ecma262/#sec-for-statement).
The initializer sees its own lexical bindings. The first
[CreatePerIterationEnvironment](https://tc39.es/ecma262/#sec-createperiterationenvironment)
copies only mutable lexical bindings, leaving hoisted var cells shared. -/
theorem loop (hi : ScopedStmts init) (ht : Scoped test) (hu : Scoped update)
    (hb : ScopedStmt body) (post : Bool) : ScopedStmt (.loop init test update body post) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine ret.enter (enterBlock e init) (enterBlock e' init)
      (fun env => (.stmts env init, [.loopInit env init test update body post])) n ?_
    refine enterBlock_congr (N' :=
      (freeStmts init ++ (test.free ++ (update.free ++ body.free))) ++ lexNames init)
      init agree (fun x hx => ?_) (fun f hf x hx => ?_) fun env env' inner => congrArg pure ?_
    · by_cases localName : x ∈ lexNames init
      · exact Or.inr localName
      · exact Or.inl (by simpa [Stmt.free, localName] using hx)
    · have member := free_mem_freeStmts (funDecl_of_mem hf) x (by simp [Stmt.free, hx])
      exact List.mem_append_left _ (List.mem_append_left _ member)
    apply hi (inner.mono fun x hx => by simp [hx])
      (k := .loopInit env init test update body post :: k)
      (l := .loopInit env' init test update body post :: l) _ n
    constructor
    · intro m f
      cases m with
      | zero => rfl
      | succ m =>
        let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
        refine ret.enter (copyBindings env fresh) (copyBindings env' fresh)
          (fun next => (.loop next fresh test update body post, [])) m ?_
        refine copyBindings_congr fresh inner (fun x hx => List.mem_append_right _ (fresh_lex init x hx))
          fun next next' same => congrArg pure (turns ret ht.bounded hu.bounded hb fresh post
            (same.mono fun x hx => ?_) m)
        rcases List.mem_append.1 hx with hx | hx
        · exact List.mem_append_right _ (fresh_lex init x hx)
        · exact List.mem_append_left _ (List.mem_append_right _ hx)
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end

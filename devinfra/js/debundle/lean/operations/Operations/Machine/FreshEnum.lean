module

public import Operations.Machine.NullReceiver
public import EsmSplit.CoreJS.FreshCell
public import EsmSplit.CoreJS.Machine.MachineCall

public section

namespace EsmSplit.Approaches.Operations.MachineFreshEnum

open CoreJS CoreJS.Machine CoreJS.FreshPropertyWrite CoreJS.LinkedBehavior

variable {w : World} {s t u : State w} {env : Env} {a c : Addr} {param : Name}
  {key value : JSString} {name : String}

theorem body (decoded : key.toString? = some name)
    (bound : env.vars.lookup param = some c)
    (cell : s.cellAt c = some { value := some (.obj a), mutable := true })
    (fresh : s.objAt a = some (withoutPrototype emptyObject))
    (written : writeObj a (insertField (.str name) (.str value)) s = .ok () t) :
    Evaluates s env (FreshEnum.body param key value) 12 (.obj a) t := by
  have read : readVar env param s = .ok (.obj a) s := by
    simp [readVar, bound, M.bind_apply, getState, cell]; rfl
  have put : Evaluates s env (.assign (.member (.var param) (.str key)) (.str value))
      9 (.str value) t := by
    refine Evaluates.assignMember (Evaluates.named read) (j := 1) (fun _ _ => rfl) ?_
    intro n
    rw [firstWrite _ decoded value fresh]
    exact written
  have again : readVar env param t = .ok (.obj a) t := by
    obtain ⟨_,h⟩ := writeObj_ok written
    cases h
    simp only [readVar,bound,M.bind_apply,getState]
    unfold State.cellAt at cell ⊢
    simp only [cell]
    rfl
  intro k n
  change Machine.run (n+2+9) (.expr env (.assign (.member (.var param) (.str key)) (.str value)),
    .seqLeft env (.var param) :: k) s = _
  rw [put]
  exact Evaluates.named again k n

def arrow (label : DisplayName) (site : Option (Nat × Nat)) (p : Name) (k v : JSString) : Func :=
  .mk label .arrow false [p] [.ret (FreshEnum.body p k v)] site

def closure (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

theorem enter (closed : Env) (label : DisplayName) (site : Option (Nat × Nat))
    (p : Name) (k v : JSString) (a : Addr) :
    enterFunction (W := w) (arrow label site p k v) closed .undef [.obj a] =
      (newCell { value := some (.obj a), mutable := true } >>= fun c =>
        pure { closed with vars := (p, c) :: closed.vars }) := by
  simp [arrow, enterFunction, enterBlock, strictArgumentsBindings, newTargetBindings,
    parameterBindings, fixedParameterBindings, declare, varNamesOf, Stmt.varNames,
    lexDecls, funDecls, newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]

theorem invoke {label : DisplayName} {site : Option (Nat × Nat)} {fn : Addr}
    (decoded : key.toString? = some name)
    (found : s.objAt fn = some (closure env (arrow label site param key value)))
    (fresh : s.objAt a = some (withoutPrototype emptyObject))
    (cell : newCell {value := some (.obj a), mutable := true} s = .ok c t)
    (put : writeObj a (insertField (.str name) (.str value)) t = .ok () u) (n : Nat) :
    Machine.call (n+18) (.obj fn) .undef [.obj a] s = .ok (.obj a) u := by
  let f := arrow label site param key value
  let closed := env.capture f.closes
  rw [Machine.call_local found rfl rfl rfl rfl]
  change (enterFunction f closed .undef [.obj a] >>= fun e =>
    (Machine.run (n+17) (.stmts e [.ret (FreshEnum.body param key value)],[]) >>= Ret.flow?) >>=
      Flow.functionResult) s = _
  rw [enter]
  simp only [M.bind_apply,cell]
  let inner := {closed with vars := (param,c) :: closed.vars}
  have run := body (env := inner) (param := param) decoded (by simp [inner]) (newCell_value cell)
    ((newCell_ok cell).2.objs _ _ fresh) put
  have done : Machine.run (n+17) (.stmts inner [.ret (FreshEnum.body param key value)],[]) t =
      .ok (.flow (.ret (.obj a))) u := by
    change Machine.run (n+3+12) (.expr inner (FreshEnum.body param key value),[.retStmt,.stmtsRest inner []]) t = _
    rw [run]
    rfl
  change ((Machine.run (n+17) (.stmts inner [.ret (FreshEnum.body param key value)],[]) >>=
    Ret.flow?) >>= Flow.functionResult) t = _
  rw [M.bind_apply,M.bind_apply,done]
  rfl

theorem evaluates {label : DisplayName} {site : Option (Nat × Nat)} {fn : Addr}
    {arg : Expr} {cost : Nat} {mid final : State w} (decoded : key.toString? = some name)
    (made : alloc (closure env (arrow label site param key value)) s = .ok fn mid)
    (plain : arg.argument = (false,arg))
    (argument : Evaluates mid env arg cost (.obj a) t)
    (allocates : allocate mid = .ok a t)
    (cell : newCell {value := some (.obj a), mutable := true} t = .ok c u)
    (put : writeObj a (insertField (.str name) (.str value)) u = .ok () final)
    (k : List Frame) (n : Nat) :
    Machine.run (n+18+(cost+8)) (.expr env (.call (.func (arrow label site param key value)) [arg]),k) s =
      Machine.run (n+18) (.ret (.val (.obj a)),k) final := by
  let f := arrow label site param key value
  have found : t.objAt fn = some (closure env f) := by
    obtain ⟨b,z,h,rest⟩ := bind_ok allocates
    obtain ⟨_,_,init,heq⟩ := bind_ok rest
    cases heq
    have keep := initializeObj_keeps a withoutPrototype (alloc_ok h).2 (alloc_ok h).1
    rw [init] at keep
    exact Extends.objs keep _ _ (alloc_objAt made)
  have callee : Evaluates s env (.func f) 1 (.obj fn) mid :=
    fun k n => resumeValue (m := makeFunc env f) (by
      change (alloc (closure env f) >>= fun a => pure (Val.obj a)) s = _
      rw [M.bind_apply,made]
      rfl) k n
  rw [show n+18+(cost+8) = n+18+4+cost+1+1+1+1 by omega]
  rw [(callee.beforeArguments [arg] k (n+18+4+cost+1)).1]
  change Machine.run (n+18+4+cost)
    (.expr env arg.argument.2,.argHead env arg.argument.1 [] :: .callArgs (.obj fn) .undef :: k) mid = _
  rw [plain]
  change Machine.run (n+18+4+cost)
    (.expr env arg,.argHead env false [] :: .callArgs (.obj fn) .undef :: k) mid = _
  rw [argument]
  exact resumeValue (invoke decoded found (MachineNullReceiver.receiver allocates).1 cell put n) k (n+18)

open MachinePathArray in
structure Argument (peer : Nat) (s : State World.probe) (env : Env) (arg : Expr) where
  cost : Nat
  plain : arg.argument = (false,arg)
  run : ∀ {w} {t u : State w} {a}, Preserved peer s t → allocate t = .ok a u →
    Evaluates t env arg cost (.obj a) u

open MachinePathArray in
def argument? (peer : Nat) (s : State World.probe) (env : Env) (x : Name) :
    (e : Expr) → Option (Argument peer s env e)
  | .obj [.proto .null] => some ⟨7,rfl,fun _ => MachineNullReceiver.literalStep⟩
  | .logical .or (.var y) (.obj [.proto .null]) => do
    guard (x == y)
    let ⟨dest,bound⟩ ← (env.vars.lookup y).attach
    let .isTrue safe := (inferInstance : Decidable (Private peer dest)) | none
    match empty : s.cellAt dest with
    | some ⟨some .undef,_⟩ =>
      return ⟨10,rfl,by
        intro w t u a held made k n
        have read : readVar env y t = .ok .undef t := by
          simp [readVar,bound,M.bind_apply,getState,held.cells dest safe,empty]; rfl
        change Machine.run (n+8+1) (.expr env (.var y),.logicalLeft env .or literal :: k) t = _
        rw [Evaluates.named read]
        exact MachineNullReceiver.literalStep (env := env) made k n⟩
    | _ => none
  | _ => none

def replay {peer r : Nat} {src mid recv bound final : State World.probe}
    {label : DisplayName} {site : Option (Nat × Nat)} {fn : Addr} {arg : Expr}
    (decoded : key.toString? = some name) (away : r ≠ 0 ∧ r ≠ peer+1) (reg : src.region = r)
    (made : alloc (closure env (arrow label site param key value)) src = .ok fn mid)
    (input : Argument peer mid env arg)
    (allocates : allocate mid = .ok a recv)
    (cell : newCell {value := some (.obj a), mutable := true} recv = .ok c bound)
    (put : writeObj a (insertField (.str name) (.str value)) bound = .ok () final)
    (last : final.region = r) :
    MachineNestedArray.Replay peer r src
      (.expr env (.call (.func (arrow label site param key value)) [arg])) (.val (.obj a)) 18 := by
  let o := closure env (arrow label site param key value)
  let b : CoreJS.Binding := {value := some (.obj a), mutable := true}
  let f := insertField (.str name) (.str value)
  have own := (MachineNullReceiver.receiver allocates).2.trans ((alloc_ok made).2.region.trans reg)
  have init (w : World) (d : Display) :
      alloc o (linkState w d src) = .ok fn (linkState w d mid) := by
    have h := wi_alloc (display := d) w (closure env (arrow label site param key value)) src
    rw [made,transportResult] at h
    exact h
  have create (w : World) (d : Display) :
      allocate (linkState w d mid) = .ok a (linkState w d recv) := by
    have eq : WorldIndependent w d allocate allocate :=
      (wi_alloc w emptyObject).bind fun addr => (wi_initializeObj w addr withoutPrototype).bind fun _ => wi_pure w addr
    have h := eq mid
    rw [allocates,transportResult] at h
    exact h
  have enterCell (w : World) (d : Display) :
      newCell b (linkState w d recv) = .ok c (linkState w d bound) := by
    have h := wi_newCell (display := d) w {value := some (.obj a), mutable := true} recv
    rw [cell,transportResult] at h
    exact h
  have written (w : World) (d : Display) :
      writeObj a f (linkState w d bound) = .ok () (linkState w d final) := by
    have nz : a.region ≠ 0 := own ▸ away.1
    rw [writeObj_of_region nz] at put ⊢
    cases put
    rfl
  refine ⟨input.cost+8,final,last,fun _ => alloc o >>= fun _ => allocate >>= fun _ =>
    newCell b >>= fun _ => writeObj a f,
    fun _ => (local_alloc o).bind' fun _ => local_allocate.bind' fun _ =>
      (local_newCell b).bind' fun _ => local_writeObj own f,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,init,create,enterCell,written]
  intro w d t kept region
  obtain ⟨v,h1,k1,r1,m1⟩ := MachinePathRecord.advance d away reg (local_alloc o) (init w d) kept region
  obtain ⟨z,h2,k2,r2,m2⟩ := MachinePathRecord.advance d away m1 local_allocate (create w d) k1 r1
  obtain ⟨y,h3,k3,r3,m3⟩ := MachinePathRecord.advance d away m2 (local_newCell b) (enterCell w d) k2 r2
  obtain ⟨endState,h4,k4,r4,_⟩ := MachinePathRecord.advance d away m3 (local_writeObj own f) (written w d) k3 r3
  refine ⟨endState,?_,k4,r4,fun n k =>
    evaluates decoded h1 input.plain (input.run k1 h2) h2 h3 h4 k n⟩
  simp only [M.bind_apply,h1,h2,h3,h4]

def plan? (peer : Nat) (s : State World.probe) : (row : LinkedUnit) →
    Option (MachinePathArray.Plan peer s row)
  | (id,.decl .var x (.call (.func (.mk label .arrow false [p]
      [.ret (.seq (.assign (.member (.var target) (.str key)) (.str v)) (.var result))] site)) [arg]),env) => do
    let .isTrue safe := (inferInstance : Decidable (id+1 ≠ peer+1 ∧ target = p ∧ result = p)) | none
    let ⟨name,decoded⟩ ← key.toString?.attach
    match made : alloc (closure env (arrow label site p key v)) {s with region := id+1} with
    | .ok fn mid =>
      let input ← argument? peer mid env x arg
      match allocates : allocate mid with
      | .ok a recv =>
        match cell : newCell {value := some (.obj a), mutable := true} recv with
        | .ok c bound =>
          match put : writeObj a (insertField (.str name) (.str v)) bound with
          | .ok () final =>
            let .isTrue last := (inferInstance : Decidable (final.region = id+1)) | none
            let tree := replay decoded ⟨Nat.succ_ne_zero _,safe.1⟩ rfl made input allocates cell put last
            show Option _ from by
              rw [safe.2.1,safe.2.2]
              exact MachineNestedArray.publish? (s := s) .var x tree
          | _ => none
        | _ => none
      | _ => none
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineFreshEnum

end

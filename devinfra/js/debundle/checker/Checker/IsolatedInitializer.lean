module

import Checker.Machine.Sites
import EsmSplit.CoreJS.Machine.MachineCallIsolation
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.CallIsolation
public import EsmSplit.CoreJS.Footprint.RegionFrame
public import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace Debundle.Checker.IsolatedInitializer

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

private theorem initializer {s : State w} {env : Env} {f : Name} {callee : Val}
    (read : readVar env f s = .ok callee s) (x : Name) (n : Nat) :
    Machine.execStmt (n+9) env (.decl .const x (.call (.var f) [])) s =
      (Machine.call (n+3) callee .undef [] >>= fun val => initVar env x val >>= fun _ => pure .normal) s := by
  let stack := [Frame.declStmt env .const x]
  change ((Next.over (.callCallee env [] :: stack) <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run (n+6) >>= Ret.flow?) s = _
  simp only [M.bind_apply, SharedPrefix.value_ok read]
  change ((Next.over stack <$> guarded (do give (.val (← Machine.call (n+3) callee .undef [])))) >>=
    Machine.run (n+3) >>= Ret.flow?) s = _
  exact congrFun (MachineSites.applyCall env x _ n) s

/-- What survives a shared initializer is a region's cells *and* objects.
Other regions, the host, and the job queue may change. -/
structure Kept (r : Nat) (s : State w) (t : State w') : Prop where
  cells : ∀ a : Addr, a.region = r → t.cellAt a = s.cellAt a
  objects : ∀ a : Addr, a.region = r → t.objAt a = s.objAt a

/-- Recover the protected region from the actual call. The subsequent lexical
initialization must not write back into it. The call itself may suspend. -/
theorem kept {s t : State w} {id : Nat} {env : Env} {f x : Name} {v : Val} {dst hidden : Addr}
    (read : readVar env f {s with region := id+1} = .ok v {s with region := id+1})
    (bound : env.vars.lookup x = some dst) (away : dst.region ≠ hidden.region)
    (isolated : CallIsolation.isolated {s with region := id+1} hidden [some dst] v [])
    (done : Machine.runUnits fuel [(id,.decl .const x (.call (.var f) []),env)] s = .ok () t) :
    Kept hidden.region s t := by
  let u : LinkedUnit := (id,.decl .const x (.call (.var f) []),env)
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right fuel 9) [u] s
  rw [show Machine.runUnits fuel [u] s = _ from done] at more
  have high := (more.resolve_left (by simp)).symm
  let active : State w := {s with region := id+1}
  have enter := initializer read x fuel
  change Machine.execStmt (fuel+9) env (.decl .const x (.call (.var f) [])) active =
    (Machine.call (fuel+3) v .undef [] >>= fun val => initVar env x val >>= fun _ => pure .normal) active at enter
  change Machine.runUnits (fuel+9) [(id,.decl .const x (.call (.var f) []),env)] s = _ at high
  simp only [Machine.runUnits, CoreJS.inRegion, modifyState, M.bind_apply] at high
  rw [show {s with region := id+1} = active from rfl, enter, M.bind_apply] at high
  have frame := (Machine.isolatedCallFrame isolated (fuel+3)).1.preserves
  cases h : Machine.call (fuel+3) v .undef [] active with
  | ok val out =>
    rw [h] at high
    change (Machine.call (fuel+3) v .undef [] active).Preserves _ _ _ at frame
    rw [h] at frame
    change Preserves hidden.region _ active out at frame
    have eq : {out.assign dst val with region := 0} = t := by
      simp only [initVar, bound, M.bind_apply, setCell] at high
      exact (Res.ok.inj high).2
    rw [← eq]
    constructor
    · intro a region
      change (out.assign dst val).cellAt a = s.cellAt a
      rw [out.cellAt_assign_other dst val a (fun same => away (same ▸ region))]
      simp only [State.cellAt, region, frame.cells]; rfl
    · intro a region
      change out.objAt a = s.objAt a
      simp only [State.objAt, region, frame.heap]; rfl
  | _ => rw [h] at high <;> contradiction

/-- Check isolation on the linked snapshot; link transport preserves the
capability graph. The certificate covers all worlds and every successful budget. -/
def check? (snapshot : State World.probe) (hidden : Addr) : (u : LinkedUnit) →
    Option (PLift (∀ w d fuel t, Machine.runUnits fuel [u] (linkState w d snapshot) = .ok () t →
      Kept hidden.region snapshot t))
  | (id, .decl .const x (.call (.var f) []), env) => do
    let ⟨src, linked⟩ ← (env.vars.lookup f).attach
    let ⟨dst, bound⟩ ← (env.vars.lookup x).attach
    match live : snapshot.cellAt src with
    | some ⟨some val, mutable⟩ =>
      if safe : dst.region ≠ hidden.region ∧
          CallIsolation.isolated {snapshot with region := id+1} hidden [some dst] val [] then
        return ⟨fun w d _ _ done => by
          let beginState := linkState w d snapshot
          have read : readVar env f {beginState with region := id+1} =
              .ok val {beginState with region := id+1} := by
            have cell : ({beginState with region := id+1} : State w).cellAt src =
                some ⟨some val, mutable⟩ := live
            simp only [readVar, linked, M.bind_apply, getState, cell]; rfl
          have preserved := kept (s := beginState) read bound safe.1 safe.2 done
          exact ⟨preserved.cells, preserved.objects⟩⟩
      else none
    | _ => none
  | _ => none

end Debundle.Checker.IsolatedInitializer
end

module

public import EsmSplit.CoreJS.ImportSurface
public import EsmSplit.CoreJS.Runtime

public section

namespace CoreJS.ImportExecution

open ImportSurface

private def selectTarget (forms : List Form) (fn site : Nat) : Except String String := do
  let some form := forms[fn]? | throw "missing callable"
  let some (_, target) := form.1[site]? | throw "missing dynamic import"
  return target

/-- An actual resolved import instruction inside the indicated callable, in
lexical order. A missing callable or occurrence cannot satisfy a site check. -/
def targetAt (file : File) (unit fn site : Nat) : Except String String := do
  selectTarget ((← observe file unit).map Callable.form) fn site

theorem sameRequest {left u right v} (same : Corresponds left u right v) (fn site : Nat) :
    targetAt left u fn site = targetAt right v fn site := by
  obtain ⟨⟨a, b, ha, hb, forms, _⟩⟩ := same
  unfold targetAt
  rw [ha, hb]
  exact congrArg (fun forms => selectTarget forms fn site) forms

/-- The selected instruction ran in the actual CoreJS primitive evaluator and
returned this promise and this entire successor state. -/
def Started {w : World} (file : File) (unit fn site : Nat) (call : Call w)
    (s : State w) (promise : Addr) (final : State w) : Prop :=
  ∃ target, targetAt file unit fn site = .ok target ∧
    prim call (.dynamicImport target) [] s = .ok (.obj promise) final

/-- Starting a load allocates the pending promise before asking the host to
load the resolved path. A host acknowledgement has an arbitrary payload and
an arbitrary successor world. Loading and settling the promise are later work. -/
theorem starts {left u right v} (same : Corresponds left u right v) {fn site : Nat} {target : String}
    (selected : targetAt left u fn site = .ok target) {w : World} (call : Call w) (s : State w)
    {objs : Array Obj} (region : s.heap[s.region]? = some objs) {reply : Primitive} {world : w.σ}
    (ack : w.step "import()" .undef [.str target] s.world.state = (.ret reply, world)) :
    let promise : Addr := ⟨s.region, objs.size⟩
    let final : State w := { s with
      heap := s.heap.set! s.region (objs.push (Promise.pendingObject promiseProto))
      world := { s.world with state := world } }
    Started left u fn site call s promise final ∧ Started right v fn site call s promise final := by
  have executed : prim call (.dynamicImport target) [] s =
      .ok (.obj ⟨s.region, objs.size⟩) { s with
        heap := s.heap.set! s.region (objs.push (Promise.pendingObject promiseProto))
        world := { s.world with state := world } } := by
    change ((alloc (Promise.pendingObject promiseProto)) >>= fun a =>
      requestImport target >>= fun _ => pure (Val.obj a)) s = _
    simp only [M.bind_apply, alloc, region, requestImport, ack, importAccepted]
    rfl
  exact ⟨⟨target, selected, executed⟩, ⟨target, (sameRequest same fn site).symm.trans selected, executed⟩⟩

end CoreJS.ImportExecution

end

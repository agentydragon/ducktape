module

public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.EvalFuel
public import EsmSplit.CoreJS.Scope
public import EsmSplit.CoreJS.SplitScopes

@[expose] public section

/-!
# CoreJS: a split that keeps the order of the statements ends as the bundle does

`order_kept_preserves`: two programs that hold the same statements under the same identities, run them in the same
order, the order of the identities, and give every statement a scope that agrees with its scope in the other program
on the names it mentions, end the same way for every world: the same result, in the same state. A bundle and a
split of it that keeps the order are two such programs.

**What `≈` is here: equality.** The result of a run is how it ended (normally, with a thrown value, at unknown code)
and the state it ended in: what was printed, the state of the world, every object and every binding. The theorem
says the two results are equal. Nothing is related up to a renaming, because a statement allocates in the region of
its identity whatever module it is in, and a closure keeps only the bindings of the names its code can mean.
What differs between the programs, the scopes of their modules, is not part of a result.

`splitProgram` builds the split of a bundle from its plan. `valid_order_kept_preserves`,
at the end, is the theorem for it: a split that `Valid` accepts and that keeps the order ends as its bundle does.
-/

namespace CoreJS

variable {W : World} {β : Type}

/-- Two programs whose scopes agree run the same way, for every bound on the depth and every world. -/
theorem run_same {P P' : Program} (hregions : P.regions = P'.regions) (htops : P.tops = P'.tops)
    (hscopes : ScopesAgree P P') (n : Nat) : runProgram W display n P = runProgram W display n P' := by
  unfold runProgram
  rw [← hregions]
  refine congrFun (?_ : _ = _) _
  rw [link_bind, link_bind, ← htops]
  refine M.bind_congr rfl fun _ => M.bind_congr_ok fun s frames s' hframes => ?_
  obtain ⟨L, L', hL, hL', hsame, hsorted⟩ := hscopes frames (declareTops_names _ hframes)
  have hsorted' : (unitsOf L').Pairwise fun a b => a.1 ≤ b.1 := by
    have h := (List.pairwise_map (f := fun u : LinkedUnit => u.1) (R := fun a b => a ≤ b)).2 hsorted
    rw [sameUnit_ids hsame] at h
    exact List.pairwise_map.1 h
  rw [hL, hL']
  show
    (initFunctions ((unitsOf L).mergeSort fun a b => decide (a.1 ≤ b.1)) >>= fun _ =>
          runUnits n (unitsOf L))
        s' =
      (initFunctions ((unitsOf L').mergeSort fun a b => decide (a.1 ≤ b.1)) >>= fun _ =>
          runUnits n (unitsOf L'))
        s'
  rw [sorted_units hsorted, sorted_units hsorted', initFunctions_same hsame, runUnits_same n hsame]

/-- **A split that keeps the order ends as the bundle does.** Two programs that have the same statements under the
same identities (`htops`, with `hregions`) and whose scopes agree end the same way: each ends with `r` exactly when
the other does, `r` being how the run ended and the whole state it ended in. For every world. -/
theorem order_kept_preserves {P P' : Program} (hregions : P.regions = P'.regions)
    (htops : P.tops = P'.tops) (hscopes : ScopesAgree P P') :
    (∀ r, Ends W display P r → Ends W display P' r) ∧ (∀ r, Ends W display P' r → Ends W display P r) :=
  ⟨fun _ ⟨n, hn, hr⟩ => ⟨n, run_same hregions htops hscopes n ▸ hn, hr⟩, fun _ ⟨n, hn, hr⟩ =>
    ⟨n, (run_same hregions htops hscopes n).symm ▸ hn, hr⟩⟩

/-- **A split that `Valid` accepts and that keeps the order ends as its bundle does**, in every world, when the
footprints say what the text says. -/
theorem valid_order_kept_preserves {W : World} {ss : List Stmt} {B : EsmSplit.UnitSummaries}
    {S : EsmSplit.ModuleAssignment} {P : EsmSplit.ModulePlan} (hvalid : EsmSplit.Valid B S P)
    (hfootprints : FootprintsOfSyntax ss B) (horder : OrderKept ss P) :
    (∀ r, Ends W display (Program.single ss) r → Ends W display (splitProgram ss B P) r) ∧
      (∀ r, Ends W display (splitProgram ss B P) r → Ends W display (Program.single ss) r) :=
  order_kept_preserves (split_holds_statements (orderKept_perm horder)).1
    (split_holds_statements (orderKept_perm horder)).2
    (split_scopes_agree hvalid hfootprints horder)

end CoreJS

end

# Glossary

Terms for checking a split by comparing its two statement orders. Where our code differs from the usual meaning, a
**Deviation:** says how.

## The method

| Term                    | Meaning here                                                                                                                                                                                             | Code                                                    |
| ----------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| Translation validation  | Check each split, instead of proving the splitter correct. [Pnueli, Siegel, Singerman 1998](https://doi.org/10.1007/BFb0054170); Necula, "Translation Validation for an Optimizing Compiler", PLDI 2000. | [`certify`](../checker/Checker/Relational/Certify.lean) |
| Certifying checker      | An accepted verdict comes with a proof, so a bug in the search cannot accept a wrong split. [McConnell et al. 2011](https://doi.org/10.1016/j.cosrev.2010.09.009) call such an output a witness.         | `Certified`                                             |
| Relational verification | Prove a property of two programs run together.                                                                                                                                                           | [`compare`](../checker/Checker/Relational/Product.lean) |
| Product program         | One program that runs both orders. [Barthe, Crespo, Kunz 2011](https://doi.org/10.1007/978-3-642-21437-0_17). **Deviation:** we never build its text. `product` walks the two statement lists.           | `product`                                               |
| Simulation relation     | What the two runs have in common at a synchronization point. Here the whole memory is equal and both runs have the same fuel left.                                                                       | `Equal`                                                 |
| Synchronization point   | A statement that both orders reach and neither can follow. The memories are compared there. Also called a cut point.                                                                                     | `synchronize`                                           |

## Memory

| Term                  | Meaning here                                                                                                                                                                                                                                   | Code                                                             |
| --------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------- |
| Footprint             | The memory a statement reads or writes, from [separation logic](https://doi.org/10.1145/3211968).                                                                                                                                              | [`Point`](../checker/Checker/Machine/Footprint/Edit.lean)        |
| Effect summary        | What a list of statements reads, writes, throws and costs, from one known state.                                                                                                                                                               | [`Effect`](../checker/Checker/Relational/Effect.lean)            |
| Frame, frame property | Memory outside a statement's footprint stays as it was.                                                                                                                                                                                        | `frame`, `frameAll`                                              |
| Escaped               | The host or an unknown statement may hold a reference to it, from escape analysis ([Choi et al. 1999](https://doi.org/10.1145/320384.320386)). **Deviation:** we decide this for a whole region, which holds everything one statement created. | [`Frontier`](../checker/Checker/Machine/Footprint/Known.lean)    |
| Local                 | Not escaped, so an unknown statement cannot change it.                                                                                                                                                                                         | outside the `Frontier`                                           |
| Havoc                 | Forget all escaped memory after an unknown statement. In Boogie and Dafny, `havoc` gives a variable an arbitrary value.                                                                                                                        | `Known.keep`                                                     |
| Symbolic value        | A name for a value the checker does not know, such as "`x` after statement 4". It can be copied but not inspected.                                                                                                                             | [`symbolName`](../checker/Checker/Machine/Footprint/Symbol.lean) |
| Heap isomorphism      | Equal memory except for the choice of addresses. Not needed yet, because an address depends only on the statement that allocates it, not on the order.                                                                                         |                                                                  |

## Outside code

| Term                   | Meaning here                                                                                                                                                                                    | Code          |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------- |
| External call          | A call to code the model does not contain.                                                                                                                                                      |               |
| Contract               | What we assume about an external: when it applies, what it reads and modifies, whether it throws, and how long the assumption holds. `HostPromise` is a first, fixed set.                       | `HostPromise` |
| Environment model      | All contracts of one run together. It starts empty.                                                                                                                                             | `Domain`      |
| Event trace            | The external calls and their arguments, in order, as in CompCert. Not in the code yet: [contracts](../cli/PLAN.md#step-1-contracts-for-outside-calls) add it.                                   |               |
| Uninterpreted function | An external of which we assume only that equal inputs give equal results, as in regression verification by Godlin and Strichman. Not in the code yet: symbolic values name bindings, not calls. |               |

## Verdicts

| Term                      | Meaning here                                                                                                                                                                                                               | Code                                                    |
| ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| Independent statements    | Both orders of the two have the same effect: they commute. The word comes from Mazurkiewicz traces. The checker compares whole effects, so statements between two synchronization points need not be independent in pairs. |                                                         |
| Fuel                      | A bound on interpreter steps.                                                                                                                                                                                              | `fuel`                                                  |
| All-outcomes equivalence  | Equal results at every fuel, including the whole memory, also when startup throws or stops. **Deviation:** this is stricter than the usual notions. It also sees memory that no code can reach any more.                   | `all-outcomes`                                          |
| Observational equivalence | No remaining code and no external can tell the programs apart. This is the usual goal. It is weaker than all-outcomes, and nothing here proves it.                                                                         |                                                         |
| Refusal                   | The checker cannot prove the orders equal.                                                                                                                                                                                 | [`Refusal`](../checker/Checker/Relational/Refusal.lean) |
| Candidate counterexample  | What a refusal describes: a way in which the programs could differ. **Deviation:** a counterexample would be a real difference. The checker may refuse equal programs.                                                     | `Refusal.explain`                                       |

## Programs and statements

| Term            | Meaning here                                                                                                                              | Code                                                        |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------- |
| Unit            | One top-level statement of the input, or one declarator of a list. Its ID is its position in the input graph.                             |                                                             |
| Linked          | The linker has built the module scopes. A linked unit pairs a statement with its module's scope. `unitsOf` lists them in execution order. | [`LinkedUnit`](../EsmSplit/CoreJS/Modules/ProgramLink.lean) |
| Opaque, unknown | A statement the model cannot run. It may do anything it can reach.                                                                        | `UnknownReason`                                             |
| Stand-in        | An unchanged module represented as one opaque unit, with its imports, exports and bindings.                                               | [`StandIn.ofSummary`](../EsmSplit/CoreJS/StandIn.lean)      |
| World           | A host: it answers every read and call that leaves the model.                                                                             | [`World`](../EsmSplit/CoreJS/World.lean)                    |
| Probe           | One concrete world. The checker links and follows statements in it. The proofs then hold for every admitted world.                        | `World.probe`                                               |
| Probe state     | The state the checker has followed the statements to: the linked state and the rows written since.                                        | [`Probe`](../checker/Checker/Machine/Footprint/Probe.lean)  |
| Display         | The names that functions and errors show. A rename changes only this.                                                                     | `Display`                                                   |

The linked papers were looked up. The attributions without a link are the usual ones for these words and were not checked
against a source.

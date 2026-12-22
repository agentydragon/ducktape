# Proof map for a certified split

Paths below are relative to [Operations](operations/Operations/). Start with
[the contract](operations/SPEC.md) for the difference between a model claim and native behavior.

1. **Intent.** `PlacementIntent.check` replays ownership from original widths and selections.
   `GraphState.applyAll_placement` in Graph transports this independent check through the log.
   `applyKeepGoing_replay` in Replay/Execution recovers the exact accepted subsequence.
2. **Links.** `GraphState.applyAll_preservesPublicExports` relates resolved public cells of each
   original module to the final installation. It does not run each module as a separate entry.
3. **Time.** `MachineFamily.CheckedFor` in Machine/Schedule compares the checkpoint for every
   admitted world, common display and fuel. `MachineCheckpoint.transfer` in Machine/Checkpoint
   derives equality after the FIFO drain. `StartupAt` in Startup/Checkpoint separately witnesses
   normal completion at a selected world and budget.
4. **Files.** Graph/Realization checks physical spellings independently of name restoration.
   Its `Realized` predicate joins the scanned sites, placement, import-write accounting and template
   reinstallation. Selector/Realization additionally checks authored routes and ordered requests.
5. **Gate.** [Application/PublishGraph](operations/Operations/Application/PublishGraph.lean)
   requires both routes to produce realization and exports. `CertifiedPublication` ties them to
   `PublishedStartup` from Graph/Trace on the same decode. The deployment replay constructor
   requires deployment verification on that decode too. The AST-only constructor has no files.
   [FixedLayoutPublication](operations/Operations/FixedLayoutPublication.lean) gives the mathematical
   composition for a supplied exact pair and source witness.

The parser, correspondence of lowering to JavaScript, and filesystem operations remain trusted.
[ModuleFiles](EsmSplit/ModuleFiles.lean) compares the staging directory before renaming it.
Later loads and client calls require separate evidence.

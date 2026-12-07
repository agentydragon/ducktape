//! Export authored source-unit claims for consumers that provide their own checker.
use anyhow::{Context, Result, ensure};
use clap::Args as ClapArgs;
use js_chunk::{JsChunk, load_js_chunks};
use ownership_subset::OwnershipSubset;
use parse_chunks::{ParsedChunks, parse_js_chunks};
use paths::normalize_module_path;
use selector_outcome::SelectorOutcome;
use selector_ownership::{
    CanonicalOwnership, ClaimSelector, FrontendChunkInput, OwnershipClaim, resolve_ownership,
};
use serde::{Deserialize, Serialize};
use source_identity::{ChunkId, SourceUnitOrdinal};
use spec::annotations::SourceMatchClaim;
use spec::{LogicalModule, ModuleImport, ModulePath, PlacementSpec};
use std::collections::{BTreeMap, BTreeSet};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::str::FromStr;
use transform_inputs::SpecSourceArgs;

mod import_priority;
mod spec_gaps;
use import_priority::{OrderCycle, Priority, place_added_owners};
use spec_gaps::{SpecGaps, chunk_spec_gaps};

#[derive(Serialize)]
struct ResolvedPlacement {
    chunk_id: String,
    source_sha256: String,
    import_order: Vec<ModulePath>,
    /// Authored `imports:` lists of owners in `import_order`, copied verbatim.
    #[serde(skip_serializing_if = "BTreeMap::is_empty")]
    module_imports: BTreeMap<ModulePath, Vec<ModuleImport>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    chunk_imports: Option<Vec<ModuleImport>>,
    units: Vec<ResolvedUnit>,
}

#[derive(Serialize)]
struct ResolvedPlacements<'a> {
    placements: &'a [ResolvedPlacement],
}

#[derive(Serialize)]
struct ResolvedUnit {
    ordinal: usize,
    owner: Option<ModulePath>,
    #[serde(skip_serializing_if = "BTreeMap::is_empty")]
    members: BTreeMap<String, String>,
}

/// Add source-backed ownership claims to one logical module in the exported chunk.
#[derive(Clone, Debug)]
struct ProposalFragment {
    owner: ModulePath,
    path: PathBuf,
}

impl FromStr for ProposalFragment {
    type Err = anyhow::Error;

    fn from_str(arg: &str) -> Result<Self> {
        let (raw, path) = arg.split_once('=').context("expected OWNER=YAML")?;
        let owner = ModulePath::parse(raw, "")?;
        ensure!(
            raw == owner.as_str(),
            "expected canonical proposal owner, got {raw:?}"
        );
        ensure!(!path.is_empty(), "missing fragment path for {owner}");
        Ok(Self {
            owner,
            path: path.into(),
        })
    }
}

/// Add source-backed ownership claims to a module in a batch export.
#[derive(Clone, Debug)]
struct ChunkProposalFragment {
    chunk: String,
    fragment: ProposalFragment,
}

impl FromStr for ChunkProposalFragment {
    type Err = anyhow::Error;

    fn from_str(arg: &str) -> Result<Self> {
        let (chunk_owner, path) = arg.split_once('=').context("expected CHUNK::OWNER=YAML")?;
        let (chunk, owner) = chunk_owner
            .split_once("::")
            .context("expected CHUNK::OWNER=YAML")?;
        ensure!(
            !chunk.is_empty(),
            "missing chunk in proposal fragment {arg:?}"
        );
        let fragment = format!("{owner}={path}").parse()?;
        Ok(Self {
            chunk: chunk.to_owned(),
            fragment,
        })
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct SelectorFragment {
    source_matches: Vec<SourceMatchClaim>,
}

/// Keep the tree's spelling (e.g. `scene/Shape`) and every existing field.
/// Returns the owners the fragments create that the authored import priority
/// does not name, in argument order; `import_priority` places them.
fn assemble(
    spec: &mut PlacementSpec,
    chunk: &str,
    fragments: &[&ProposalFragment],
) -> Result<Vec<ModulePath>> {
    let mut added = Vec::new();
    if fragments.is_empty() {
        return Ok(added);
    }
    let modules = spec.logical_modules.entry(chunk.to_owned()).or_default();
    let authored = spec.import_order.get(chunk);
    let mut paths = BTreeMap::new();
    for raw in modules.keys() {
        let owner = ModulePath::parse(raw, "")?;
        ensure!(
            paths.insert(owner.clone(), raw.clone()).is_none(),
            "duplicate canonical owner {chunk}::{owner}"
        );
    }
    for fragment in fragments {
        let owner = &fragment.owner;
        let path = &fragment.path;
        let contents =
            std::fs::read(path).with_context(|| format!("read fragment {}", path.display()))?;
        let fragment: SelectorFragment = serde_yaml::from_slice(&contents).with_context(|| {
            format!(
                "parse selector fragment {} for {chunk}::{owner}",
                path.display()
            )
        })?;
        ensure!(
            !fragment.source_matches.is_empty(),
            "empty selector fragment {}",
            path.display()
        );
        let raw = paths.entry(owner.clone()).or_insert_with(|| {
            if !authored.is_some_and(|order| order.contains(owner)) {
                added.push(owner.clone());
            }
            owner.to_string()
        });
        modules
            .entry(raw.clone())
            .or_default()
            .source_matches
            .extend(fragment.source_matches);
    }
    Ok(added)
}

enum PlacementShape {
    Single,
    Batch,
}

#[derive(Debug, ClapArgs)]
struct PlacementOutputs {
    /// Retain only these canonical modules, member names and anonymous indices.
    #[arg(long)]
    ownership_subset: Option<PathBuf>,
    /// Also write the unfiltered view of this solve.
    #[arg(long, requires = "ownership_subset")]
    canonical_out: Option<PathBuf>,
    /// Destination JSON file.
    #[arg(long)]
    out: PathBuf,
    /// Also write a spec-gap report for the selected view: owners reading a
    /// top-level binding that stays in the chunk or belongs to an owner later
    /// in `import_order`, and unclaimed units between units of one owner.
    #[arg(long)]
    spec_gaps_out: Option<PathBuf>,
    /// Also write every selector's outcome (`resolved_by` included), in
    /// selector-identity order, even when a claim then fails the command.
    #[arg(long)]
    outcomes_out: Option<PathBuf>,
}

impl PlacementOutputs {
    fn resolve_and_write(
        &self,
        source: &SpecSourceArgs,
        chunks: &[String],
        fragments: &[(&str, &ProposalFragment)],
        shape: PlacementShape,
    ) -> Result<()> {
        let subset = self.ownership_subset.as_deref();
        let canonical_out = self.canonical_out.as_deref();
        ensure!(
            canonical_out.is_none() || subset.is_some(),
            "--canonical-out requires --ownership-subset"
        );
        ensure!(
            canonical_out != Some(self.out.as_path()),
            "canonical and selected outputs must be distinct"
        );
        ensure!(
            self.spec_gaps_out
                .as_deref()
                .is_none_or(|path| { path != self.out.as_path() && Some(path) != canonical_out }),
            "the spec-gap report must have its own output path"
        );
        ensure!(
            self.outcomes_out.as_deref().is_none_or(|path| {
                path != self.out.as_path()
                    && Some(path) != canonical_out
                    && Some(path) != self.spec_gaps_out.as_deref()
            }),
            "the outcomes report must have its own output path"
        );
        let mut outcomes = Vec::new();
        let resolution = resolve_placements_inner(
            source,
            chunks,
            subset,
            fragments,
            canonical_out.is_some(),
            self.spec_gaps_out.is_some(),
            &mut outcomes,
        );
        if let Some(path) = &self.outcomes_out {
            outcomes.sort_by(|left, right| left.identity().cmp(&right.identity()));
            let reports = outcomes
                .iter()
                .map(SelectorOutcome::to_report)
                .collect::<Vec<_>>();
            write_json(path, &reports, fresh_output(canonical_out, fragments))?;
        }
        let Resolution {
            selected,
            canonical,
            gaps,
        } = resolution?;
        if let Some(path) = &self.spec_gaps_out {
            write_json(
                path,
                &SpecGaps::new(gaps),
                fresh_output(canonical_out, fragments),
            )?;
        }
        let fresh = fresh_output(canonical_out, fragments);
        let write = |path: &Path, placements: &[ResolvedPlacement]| match shape {
            PlacementShape::Single => write_json(path, &placements[0], fresh),
            PlacementShape::Batch => write_json(path, &ResolvedPlacements { placements }, fresh),
        };
        if let Some(path) = canonical_out {
            write(
                path,
                &canonical.context("missing canonical placement output")?,
            )?;
        }
        write(&self.out, &selected)
    }
}

/// Proposal inputs may live anywhere. Never truncate an authored file via an
/// output path (including symlinks or hard links) in these modes.
fn fresh_output(canonical_out: Option<&Path>, fragments: &[(&str, &ProposalFragment)]) -> bool {
    canonical_out.is_some() || !fragments.is_empty()
}

/// The canonical entry of a parsed chunk; `file` overrides the entry.
fn frontend_input<'a>(
    js_chunks: &'a BTreeMap<String, (ChunkId, JsChunk)>,
    chunk_id: &'a str,
    file: Option<&str>,
) -> Result<FrontendChunkInput<'a>> {
    let (chunk_id_interned, js) = js_chunks
        .get(chunk_id)
        .with_context(|| format!("missing input chunk {chunk_id}"))?;
    let path = match file {
        Some(file) => normalize_module_path(file)?,
        None => js.entry_file.clone(),
    };
    let runtime_file = js
        .get_file(&path)
        .with_context(|| format!("missing entry file {path} for chunk {chunk_id}"))?;
    let runtime_ast = runtime_file
        .ast()
        .with_context(|| format!("missing entry AST for chunk {chunk_id}"))?;
    Ok(FrontendChunkInput {
        chunk_id,
        chunk_id_interned: *chunk_id_interned,
        runtime_file,
        runtime_ast,
    })
}

struct Resolution {
    selected: Vec<ResolvedPlacement>,
    canonical: Option<Vec<ResolvedPlacement>>,
    gaps: Vec<spec_gaps::ChunkSpecGaps>,
}

fn resolve_placements_inner(
    source: &SpecSourceArgs,
    chunks: &[String],
    subset: Option<&Path>,
    fragments: &[(&str, &ProposalFragment)],
    include_canonical: bool,
    include_gaps: bool,
    outcomes: &mut Vec<SelectorOutcome>,
) -> Result<Resolution> {
    ensure!(!chunks.is_empty(), "at least one --chunk is required");
    let mut unique_chunks = BTreeSet::new();
    for chunk in chunks {
        ensure!(
            unique_chunks.insert(chunk.clone()),
            "duplicate requested chunk {chunk:?}"
        );
    }

    let mut spec = source.load_placement()?;
    let chunk_ids = spec.chunks.clone();
    for chunk in chunks {
        ensure!(
            chunk_ids.contains(chunk),
            "unknown materialized chunk {chunk:?}"
        );
    }
    for (chunk, _) in fragments {
        ensure!(
            unique_chunks.contains(*chunk),
            "proposal fragment targets unrequested chunk {chunk:?}"
        );
    }
    let mut added = BTreeMap::new();
    for chunk in chunks {
        let chunk_fragments = fragments
            .iter()
            .filter(|(fragment_chunk, _)| *fragment_chunk == chunk.as_str())
            .map(|(_, fragment)| *fragment)
            .collect::<Vec<_>>();
        added.insert(chunk, assemble(&mut spec, chunk, &chunk_fragments)?);
    }

    let loaded = load_js_chunks(&spec.inputs.input_root, &spec.inputs.js_list_path)?;
    check_import_chunks(&spec.logical_modules, |id| {
        loaded.chunk_table.get(id).is_some()
    })?;
    for (chunk, imports) in &spec.chunk_imports {
        ensure!(
            chunk_ids.contains(chunk),
            "chunk_imports: unknown materialized chunk {chunk:?}"
        );
        for entry in imports {
            if let ModuleImport::Chunk { chunk: id } | ModuleImport::Qualified { chunk: id, .. } =
                entry
            {
                ensure!(
                    loaded.chunk_table.get(id).is_some(),
                    "{chunk}: chunk_imports: unknown input chunk {id:?}"
                );
            }
        }
    }
    // Hash the actual bytes supplied to SWC. SourceMap can normalize a UTF-8 BOM.
    let source_file = spec
        .file
        .as_deref()
        .map(normalize_module_path)
        .transpose()?;
    let mut source_hashes = BTreeMap::new();
    for chunk in chunks {
        let id = loaded
            .chunk_table
            .get(chunk)
            .with_context(|| format!("missing input chunk {chunk}"))?;
        let source = loaded.chunks.get(id.0).context("missing chunk input")?;
        let hash = graph_provenance::sha256(
            source
                .get_file(source_file.as_deref().unwrap_or(&source.entry_file))
                .and_then(|f| f.source())
                .context("missing chunk source")?
                .as_bytes(),
        );
        source_hashes.insert(chunk.clone(), hash);
    }
    let ParsedChunks {
        chunks: parsed,
        chunk_table,
    } = parse_js_chunks(loaded)?;
    let js_chunks = parsed
        .into_iter()
        .filter_map(|chunk| {
            let name = chunk_table.name(chunk.chunk_id);
            chunk_ids
                .contains(name)
                .then(|| (name.to_owned(), (chunk.chunk_id, chunk.into_js_chunk(name))))
        })
        .collect::<BTreeMap<_, _>>();
    let inputs = chunk_ids
        .iter()
        .map(|chunk_id| frontend_input(&js_chunks, chunk_id, spec.file.as_deref()))
        .collect::<Result<Vec<_>>>()?;
    let reference_chunks = added
        .iter()
        .filter_map(|(chunk, owners)| {
            (include_gaps || !owners.is_empty()).then_some(chunk.as_str())
        })
        .collect();
    let mut resolved = resolve_ownership(inputs, &spec, &reference_chunks, outcomes)?;

    let subset = subset.map(OwnershipSubset::read).transpose()?;
    if let Some(view) = &subset {
        ensure!(
            view.placements.is_empty(),
            "resolve-placement selects canonical owners; fresh placements are not supported"
        );
        view.validate(
            &spec.logical_modules,
            &chunk_ids.into_iter().collect::<Vec<_>>(),
        )?;
    }

    let mut selected = Vec::with_capacity(chunks.len());
    let mut canonical = include_canonical.then(|| Vec::with_capacity(chunks.len()));
    let mut gaps = Vec::new();
    for chunk in chunks {
        let mut ownership = resolved
            .remove(chunk)
            .with_context(|| format!("chunk {chunk} lacks canonical ownership"))?;
        let source_sha256 = source_hashes
            .remove(chunk)
            .context("missing chunk source hash")?;
        let authored = spec
            .import_order
            .get(chunk)
            .map(Vec::as_slice)
            .unwrap_or_default();
        let added = added.get(chunk).map(Vec::as_slice).unwrap_or_default();
        let modules = spec.logical_modules.get(chunk);
        apply_residual_intervals(&mut ownership, chunk, &source_sha256, modules)?;
        let (mut selection, cycles) = placement_view(
            &ownership,
            chunk,
            &source_sha256,
            (authored, added),
            subset.as_ref(),
        )?;
        selection.module_imports = declared_imports(modules, &selection.import_order)?;
        selection.chunk_imports = spec.chunk_imports.get(chunk).cloned();
        if let Some(canonical) = &mut canonical {
            let mut view =
                placement_view(&ownership, chunk, &source_sha256, (authored, added), None)?.0;
            view.module_imports = declared_imports(modules, &view.import_order)?;
            view.chunk_imports = selection.chunk_imports.clone();
            canonical.push(view);
        }
        if include_gaps {
            gaps.push(chunk_spec_gaps(
                chunk,
                &selection.import_order,
                &selection.units,
                ownership
                    .references
                    .as_deref()
                    .context("missing spec-gap references")?,
                cycles,
            ));
        }
        selected.push(selection);
    }
    Ok(Resolution {
        selected,
        canonical,
        gaps,
    })
}

fn write_json<T: Serialize>(path: &Path, value: &T, fresh: bool) -> Result<()> {
    let file = if fresh {
        std::fs::File::create_new(path)
    } else {
        std::fs::File::create(path)
    }
    .with_context(|| format!("open resolved placement output {}", path.display()))?;
    // Buffer the whole document, rather than issuing a syscall per JSON token.
    (&file)
        .write_all(&serde_json::to_vec(value)?)
        .with_context(|| format!("write resolved placement {}", path.display()))
}

/// Check the complete structural placement before a subset can hide claims.
fn apply_residual_intervals(
    canonical: &mut CanonicalOwnership,
    chunk: &str,
    source_sha256: &str,
    modules: Option<&BTreeMap<String, LogicalModule>>,
) -> Result<()> {
    let intervals = modules.into_iter().flatten().filter_map(|(module, spec)| {
        spec.residual_interval
            .as_ref()
            .map(|interval| (module, interval))
    });
    let structural: BTreeSet<_> = canonical
        .claims
        .iter()
        .map(|claim| claim.ordinal.0)
        .collect();
    let mut claimed = BTreeMap::new();
    for (raw, interval) in intervals {
        let module = ModulePath::parse(raw, "")?;
        let label = format!("{chunk}::{module}: residual_interval");
        ensure!(
            interval.source_sha256 == source_sha256,
            "{label}: stale source_sha256"
        );
        ensure!(
            interval.start < interval.end && interval.end <= canonical.unit_count,
            "{label}: interval must be nonempty and inside the source's {} units",
            canonical.unit_count
        );
        let remaining = (interval.start..interval.end)
            .filter(|&ordinal| canonical.executable[ordinal] && !structural.contains(&ordinal))
            .collect::<Vec<_>>();
        ensure!(
            !remaining.is_empty() && remaining == interval.expected_units,
            "{label}: unclaimed executable units differ from expected_units ({} actual, {} expected)",
            remaining.len(),
            interval.expected_units.len()
        );
        for ordinal in remaining {
            if let Some(previous) = claimed.insert(ordinal, module.clone()) {
                anyhow::bail!(
                    "{label}: source-unit ordinal {ordinal} is already claimed by residual_interval in {previous}"
                );
            }
            canonical.claims.push(OwnershipClaim {
                ordinal: SourceUnitOrdinal(ordinal),
                module: module.clone(),
                selector: ClaimSelector::Residual,
            });
        }
    }
    Ok(())
}

/// `(authored, added)`: the tree's import priority and the owners only
/// fragments create, placed by who reads whom in this view.
fn placement_view(
    canonical: &CanonicalOwnership,
    chunk: &str,
    source_sha256: &str,
    (authored, added): (&[ModulePath], &[ModulePath]),
    subset: Option<&OwnershipSubset>,
) -> Result<(ResolvedPlacement, Vec<OrderCycle>)> {
    let keep = subset.map(|view| {
        view.modules_for_chunk(chunk)
            .into_iter()
            .map(|m| (m.module.clone(), m))
            .collect::<BTreeMap<_, _>>()
    });
    let mut units: Vec<_> = (0..canonical.unit_count)
        .map(|ordinal| ResolvedUnit {
            ordinal,
            owner: None,
            members: BTreeMap::new(),
        })
        .collect();
    let mut owners = BTreeSet::new();
    for claim in &canonical.claims {
        if let Some(keep) = &keep {
            let Some(module) = keep.get(&claim.module) else {
                continue;
            };
            let selected = match &claim.selector {
                ClaimSelector::Member { readable, .. } => module
                    .bindings
                    .as_ref()
                    .is_none_or(|names| names.contains(readable)),
                ClaimSelector::Anonymous(i) => module
                    .anonymous_statements
                    .as_ref()
                    .is_none_or(|indices| indices.contains(i)),
                ClaimSelector::Residual => {
                    module.bindings.is_none() && module.anonymous_statements.is_none()
                }
            };
            if !selected {
                continue;
            }
        }
        let row = &mut units[claim.ordinal.0];
        owners.insert(claim.module.clone());
        row.owner = Some(claim.module.clone());
        if let ClaimSelector::Member { binding, readable } = &claim.selector {
            ensure!(
                row.members
                    .insert(binding.clone(), readable.clone())
                    .is_none(),
                "duplicate resolved member on unit {}",
                row.ordinal
            );
        }
    }
    let Priority {
        order: priority,
        cycles,
    } = if added.is_empty() {
        Priority {
            order: authored.to_vec(),
            cycles: Vec::new(),
        }
    } else {
        let unit_owners: Vec<_> = units.iter().map(|unit| unit.owner.as_ref()).collect();
        place_added_owners(
            authored,
            added,
            &unit_owners,
            canonical
                .references
                .as_deref()
                .context("missing proposal ordering references")?,
        )
    };
    let mut import_order = Vec::new();
    let mut seen = BTreeSet::new();
    for path in &priority {
        ensure!(
            seen.insert(path),
            "duplicate authored import priority {chunk}::{path}"
        );
        if owners.remove(path) {
            import_order.push(path.clone());
        }
    }
    ensure!(
        owners.is_empty(),
        "retained owners absent from authored import priority in {chunk}: {owners:?}"
    );
    Ok((
        ResolvedPlacement {
            chunk_id: chunk.to_owned(),
            source_sha256: source_sha256.to_owned(),
            import_order,
            module_imports: BTreeMap::new(),
            chunk_imports: None,
            units,
        },
        cycles,
    ))
}

/// Every `chunk:` entry of a declared import list names an input chunk.
fn check_import_chunks(
    logical_modules: &BTreeMap<String, BTreeMap<String, LogicalModule>>,
    known: impl Fn(&str) -> bool,
) -> Result<()> {
    for (chunk, modules) in logical_modules {
        for (module, declared) in modules {
            for entry in declared.imports.iter().flatten() {
                if let ModuleImport::Chunk { chunk: id }
                | ModuleImport::Qualified { chunk: id, .. } = entry
                {
                    ensure!(
                        known(id),
                        "{chunk}::{module}: imports: unknown chunk `{id}` (not an input chunk)"
                    );
                }
            }
        }
    }
    Ok(())
}

/// The authored `imports:` lists of the owners `import_order` retains, copied
/// verbatim. Owners without a list are absent: the consumer derives theirs.
fn declared_imports(
    modules: Option<&BTreeMap<String, LogicalModule>>,
    import_order: &[ModulePath],
) -> Result<BTreeMap<ModulePath, Vec<ModuleImport>>> {
    let mut out = BTreeMap::new();
    for (raw, module) in modules.into_iter().flatten() {
        let Some(imports) = &module.imports else {
            continue;
        };
        let owner = ModulePath::parse(raw, "")?;
        if import_order.contains(&owner) {
            out.insert(owner, imports.clone());
        }
    }
    Ok(out)
}

/// Export one chunk's resolved ownership without invoking a split backend.
#[derive(Debug, ClapArgs)]
pub struct ResolvePlacementArgs {
    #[command(flatten)]
    context: SpecSourceArgs,
    /// Materialized chunk ID from the canonical spec.
    #[arg(long)]
    chunk: String,
    /// Append a source_matches-only fragment to OWNER in this chunk; repeat for multiple files.
    #[arg(long, value_name = "OWNER=YAML")]
    proposal_fragment: Vec<ProposalFragment>,
    #[command(flatten)]
    output: PlacementOutputs,
}

impl ResolvePlacementArgs {
    pub fn run(self) -> Result<()> {
        let fragments = self
            .proposal_fragment
            .iter()
            .map(|fragment| (self.chunk.as_str(), fragment))
            .collect::<Vec<_>>();
        self.output.resolve_and_write(
            &self.context,
            std::slice::from_ref(&self.chunk),
            &fragments,
            PlacementShape::Single,
        )
    }
}

/// Export several chunks' resolved ownership with one shared source preparation and selector solve.
#[derive(Debug, ClapArgs)]
pub struct ResolvePlacementsArgs {
    #[command(flatten)]
    context: SpecSourceArgs,
    /// Materialized chunk IDs from the canonical spec; repeat to export a batch.
    #[arg(long, required = true, value_name = "CHUNK")]
    chunk: Vec<String>,
    /// Append a source_matches-only fragment to CHUNK::OWNER in this batch; repeat for multiple files.
    #[arg(long, value_name = "CHUNK::OWNER=YAML")]
    proposal_fragment: Vec<ChunkProposalFragment>,
    #[command(flatten)]
    output: PlacementOutputs,
}

impl ResolvePlacementsArgs {
    pub fn run(self) -> Result<()> {
        let fragments = self
            .proposal_fragment
            .iter()
            .map(|fragment| (fragment.chunk.as_str(), &fragment.fragment))
            .collect::<Vec<_>>();
        self.output.resolve_and_write(
            &self.context,
            &self.chunk,
            &fragments,
            PlacementShape::Batch,
        )
    }
}

#[cfg(test)]
mod declared_imports_tests {
    use super::*;

    fn path(raw: &str) -> ModulePath {
        ModulePath::parse(raw, "").unwrap()
    }

    fn modules() -> BTreeMap<String, LogicalModule> {
        let declared = |imports| LogicalModule {
            imports: Some(imports),
            ..LogicalModule::default()
        };
        BTreeMap::from([
            (
                "a".to_owned(),
                declared(vec![
                    ModuleImport::Module { module: path("b") },
                    ModuleImport::Chunk {
                        chunk: "vendor".to_owned(),
                    },
                ]),
            ),
            ("b".to_owned(), LogicalModule::default()),
            (
                "filtered".to_owned(),
                declared(vec![ModuleImport::Module { module: path("a") }]),
            ),
        ])
    }

    #[test]
    fn retained_owners_keep_their_authored_lists_verbatim() {
        let modules = modules();
        let declared = declared_imports(Some(&modules), &[path("a"), path("b")]).unwrap();
        assert_eq!(
            declared,
            BTreeMap::from([(path("a"), modules["a"].imports.clone().unwrap())])
        );
    }

    #[test]
    fn a_chunk_entry_must_name_an_input_chunk() {
        let chunks = BTreeMap::from([("main".to_owned(), modules())]);
        assert!(check_import_chunks(&chunks, |id| id == "vendor").is_ok());
        let error = check_import_chunks(&chunks, |_| false).unwrap_err();
        assert!(
            error.to_string().contains("unknown chunk `vendor`"),
            "{error}"
        );
    }
}

#[cfg(test)]
mod residual_interval_tests {
    use super::*;
    use spec::ResidualInterval;

    #[test]
    fn checks_exact_executable_coverage_against_full_structural_placement() {
        let owner = |name| ModulePath::parse(name, "").unwrap();
        let modules = BTreeMap::from([(
            "residual".to_owned(),
            LogicalModule {
                residual_interval: Some(ResidualInterval {
                    source_sha256: "source-fingerprint".to_owned(),
                    start: 0,
                    end: 4,
                    expected_units: vec![1],
                }),
                ..LogicalModule::default()
            },
        )]);
        let placement = |claimed| CanonicalOwnership {
            unit_count: 4,
            executable: vec![false, true, true, false],
            claims: vec![OwnershipClaim {
                ordinal: SourceUnitOrdinal(claimed),
                module: owner("pinned"),
                selector: ClaimSelector::Anonymous(0),
            }],
            references: None,
        };

        let mut canonical = placement(2);
        apply_residual_intervals(&mut canonical, "main", "source-fingerprint", Some(&modules))
            .unwrap();
        assert!(matches!(
            canonical.claims[1].selector,
            ClaimSelector::Residual
        ));
        assert_eq!(canonical.claims[1].ordinal, SourceUnitOrdinal(1));
        assert_eq!(canonical.claims[1].module, owner("residual"));

        for (claimed, digest, message) in [
            (2, "different", "stale source_sha256"),
            (1, "source-fingerprint", "unclaimed executable units differ"),
        ] {
            let error =
                apply_residual_intervals(&mut placement(claimed), "main", digest, Some(&modules))
                    .unwrap_err();
            assert!(error.to_string().contains(message), "{error}");
        }
    }
}

//! Export authored source-unit claims for consumers that provide their own checker.
use anyhow::{Context, Result, ensure};
use artifact::paths::normalize_module_path;
use artifact::{JsChunk, load_js_chunks};
use clap::Args as ClapArgs;
use ownership_subset::OwnershipSubset;
use parse_chunks::{ParsedChunks, parse_js_chunks};
use selector_outcome::SelectorOutcome;
use selector_ownership::{
    CanonicalOwnership, ClaimSelector, FrontendChunkInput, resolve_ownership,
};
use selector_resolve::Elimination;
use serde::{Deserialize, Serialize};
use source_identity::ChunkId;
use spec::annotations::SourceMatchClaim;
use spec::{ModulePath, PlacementSpec};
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
pub struct ProposalFragment {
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
pub struct ChunkProposalFragment {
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
        elimination: Elimination,
        warnings: &mut Vec<SelectorOutcome>,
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
            elimination,
            SelectorReports {
                warnings,
                outcomes: &mut outcomes,
            },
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

/// Where one resolve reports: warnings for stderr, and every outcome for
/// `--outcomes-out`.
struct SelectorReports<'a> {
    warnings: &'a mut Vec<SelectorOutcome>,
    outcomes: &'a mut Vec<SelectorOutcome>,
}

fn resolve_placements_inner(
    source: &SpecSourceArgs,
    chunks: &[String],
    subset: Option<&Path>,
    fragments: &[(&str, &ProposalFragment)],
    include_canonical: bool,
    elimination: Elimination,
    reports: SelectorReports<'_>,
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
    // Hash the actual bytes supplied to SWC. SourceMap can normalize a UTF-8 BOM.
    let mut source_hashes = BTreeMap::new();
    for chunk in chunks {
        let id = loaded
            .chunk_table
            .get(chunk)
            .with_context(|| format!("missing input chunk {chunk}"))?;
        let source = loaded.chunks.get(id.0).context("missing chunk input")?;
        let hash = graph_provenance::sha256(
            source
                .get_file(&source.entry_file)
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
    let mut resolved = resolve_ownership(
        inputs,
        &spec,
        elimination,
        reports.warnings,
        reports.outcomes,
    )?;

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
    let mut gaps = Vec::with_capacity(chunks.len());
    for chunk in chunks {
        let ownership = resolved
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
        let (selection, cycles) = placement_view(
            &ownership,
            chunk,
            &source_sha256,
            (authored, added),
            subset.as_ref(),
        )?;
        if let Some(canonical) = &mut canonical {
            canonical.push(
                placement_view(&ownership, chunk, &source_sha256, (authored, added), None)?.0,
            );
        }
        gaps.push(chunk_spec_gaps(
            chunk,
            &selection.import_order,
            &selection.units,
            &ownership.references,
            cycles,
        ));
        selected.push(selection);
    }
    Ok(Resolution {
        selected,
        canonical,
        gaps,
    })
}

/// Run one resolve, then write its selector warnings to stderr even when it
/// failed. A failed write never hides the operation's own error.
fn run_reporting_warnings(
    stderr: &mut (dyn std::io::Write + Send),
    operation: impl FnOnce(&mut Vec<SelectorOutcome>) -> Result<()>,
) -> Result<()> {
    let mut warnings = Vec::new();
    let result = operation(&mut warnings);
    match (result, write_selector_warnings(stderr, warnings)) {
        (result, Ok(())) => result,
        (Ok(()), Err(emission)) => Err(emission),
        (Err(operation), Err(emission)) => Err(operation.context(emission)),
    }
}

/// Chunks in name order; within a chunk, outcomes in selector-identity order.
fn write_selector_warnings(
    stderr: &mut (dyn std::io::Write + Send),
    warnings: Vec<SelectorOutcome>,
) -> Result<()> {
    let mut by_chunk = BTreeMap::<String, Vec<SelectorOutcome>>::new();
    for warning in warnings {
        by_chunk
            .entry(warning.chunk.clone())
            .or_default()
            .push(warning);
    }
    for outcomes in by_chunk.values_mut() {
        outcomes.sort_by(|left, right| left.identity().cmp(&right.identity()));
    }
    for warning in by_chunk.values().flatten() {
        writeln!(stderr, "{}", warning.render_line())
            .context("writing selector warnings to stderr")?;
    }
    stderr
        .flush()
        .context("flushing selector warnings to stderr")
}

fn elimination(no_elimination: bool) -> Elimination {
    if no_elimination {
        Elimination::Forbidden
    } else {
        Elimination::Allowed
    }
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
    let unit_owners: Vec<_> = units.iter().map(|unit| unit.owner.as_ref()).collect();
    let Priority {
        order: priority,
        cycles,
    } = place_added_owners(authored, added, &unit_owners, &canonical.references);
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
            units,
        },
        cycles,
    ))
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
    /// Refuse a selector that is unique only because other selectors took
    /// its other candidates (`resolved_by: elimination` or `referenced_by`).
    #[arg(long)]
    no_elimination: bool,
    #[command(flatten)]
    output: PlacementOutputs,
}

impl ResolvePlacementArgs {
    pub fn run(self, stderr: &mut (dyn std::io::Write + Send)) -> Result<()> {
        run_reporting_warnings(stderr, |warnings| {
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
                elimination(self.no_elimination),
                warnings,
            )
        })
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
    /// Refuse a selector that is unique only because other selectors took
    /// its other candidates (`resolved_by: elimination` or `referenced_by`).
    #[arg(long)]
    no_elimination: bool,
    #[command(flatten)]
    output: PlacementOutputs,
}

impl ResolvePlacementsArgs {
    pub fn run(self, stderr: &mut (dyn std::io::Write + Send)) -> Result<()> {
        run_reporting_warnings(stderr, |warnings| {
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
                elimination(self.no_elimination),
                warnings,
            )
        })
    }
}

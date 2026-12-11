use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail};
use serde::{Deserialize, Serialize};

use output_layout::DebundleOutputLayout;
use spec::vendor_marks::{
    BundledPartialSwapBundle, BundledPartialSwapMark, BundledPartialSwapPackage, PartialSwapMark,
    PartialSwapPackage, PartialSwapSymbol, SwapMark, VendorLevel, VendorMark,
};
use spec::{
    ChunkExportPurity, ChunkRenames, DependencyGraphOptions, EmitBrowserHarnessConfig,
    LoadJsChunksArgs, LogicalModule, MaterializeLogicalModulesConfig, ModuleImport, ModulePath,
    PlacementSpec, SwapVendorChunksConfig, TransformSpec, UnassignedMode, WrapperShape,
    WriteJsTreeConfig,
};
use spec_modules::{collect_module_files, module_path_from_file, read_module_file};

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct CompileSpecTreeOptions {
    pub config_path: PathBuf,
    pub modules_root: PathBuf,
    pub vendor_marks_path: PathBuf,
    pub source_root: Option<PathBuf>,
    pub out_root: PathBuf,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct AuthoringConfig {
    main_chunk_id: String,
    /// Optional module trees, relative to `--tree-modules`, each mapped to
    /// the chunk its modules are scoped to. When omitted, every module below
    /// `--tree-modules` belongs to `main_chunk_id`. When present, only the
    /// listed subtrees are loaded; several trees may scope to one chunk.
    #[serde(default)]
    module_roots: BTreeMap<PathBuf, String>,
    inputs: AuthoringInputs,
    #[serde(default)]
    host_behavior: spec::HostBehavior,
    #[serde(default)]
    program_premises: spec::ProgramPremises,
    /// Optional: only meaningful for a browser-delivered chunk. Omit for a
    /// target with no HTML entry point (e.g. a Node CLI bundle) to skip the
    /// browser-harness emit step entirely.
    #[serde(default)]
    browser_harness: Option<BrowserHarnessPolicy>,
    /// Write the materialized JS tree, independent of `browser_harness`.
    /// A browser target gets this for free as a side effect of
    /// `emit_browser_harness` and doesn't need to also set this; a target
    /// with no HTML entry point (e.g. a Node CLI bundle) needs this to get
    /// any emitted JS output at all. Default false.
    #[serde(default)]
    write_js_tree: bool,
    /// Per-chunk `unassigned_mode` policy. Required: every chunk this
    /// authoring tree materialises must appear here. The downstream
    /// pipeline validator enforces the same invariant on the compiled
    /// `TransformSpec`; declaring it in the authoring config keeps
    /// the policy next to the modules tree it governs.
    unassigned_mode: BTreeMap<String, UnassignedMode>,
    /// Per-chunk opt-ins for conditionally-correct analyses (see
    /// <rust_pipeline/docs/design.md> → "Conditionally-correct
    /// optimizations"). Default empty — each chunk uses the
    /// strictly-conservative analysis path unless it opts in here.
    #[serde(default)]
    chunk_analysis_options: BTreeMap<String, DependencyGraphOptions>,
    /// Author-asserted pure exports, keyed by defining chunk. See
    /// `TransformSpec::chunk_export_purity`.
    #[serde(default)]
    chunk_export_purity: BTreeMap<String, ChunkExportPurity>,
    /// Canonical per-chunk in-place renames from `TransformSpec`.
    /// Entries may target any configured input chunk.
    #[serde(default)]
    chunk_renames: BTreeMap<String, ChunkRenames>,
    /// Explicit per-chunk priority over emitted non-entry owners.
    #[serde(default)]
    import_order: BTreeMap<String, Vec<ModulePath>>,
    #[serde(default, deserialize_with = "spec::deserialize_chunk_imports")]
    chunk_imports: BTreeMap<String, Vec<ModuleImport>>,
    /// Source-order phase plans supported by the Operations CLI.
    #[serde(default, deserialize_with = "deserialize_startup_phases")]
    startup_phases: BTreeMap<String, StartupPhases>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct StartupPhases {
    colocate: Option<Vec<StartupOrdinalRange>>,
    retained: Option<StartupOrdinalRange>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct StartupOrdinalRange {
    first: usize,
    last: usize,
}

fn deserialize_startup_phases<'de, D>(
    deserializer: D,
) -> std::result::Result<BTreeMap<String, StartupPhases>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let phases = BTreeMap::<String, StartupPhases>::deserialize(deserializer)?;
    for (chunk, options) in &phases {
        for (key, range) in options
            .colocate
            .iter()
            .flatten()
            .map(|range| ("colocate", range))
            .chain(options.retained.iter().map(|range| ("retained", range)))
        {
            if range.first > range.last {
                return Err(serde::de::Error::custom(format_args!(
                    "startup_phases.{chunk}.{key}: reversed range {}–{}",
                    range.first, range.last
                )));
            }
        }
    }
    Ok(phases)
}

/// Update one chunk's priority while retaining every other YAML claim and
/// metadata field from the existing authoring configuration.
pub fn update_chunk_import_order(
    config_bytes: &[u8],
    chunk_id: &str,
    priority: Vec<ModulePath>,
) -> Result<Vec<u8>> {
    let (_, mut config_value) = parse_authoring_config(config_bytes)?;
    let mapping = config_value
        .as_mapping_mut()
        .context("authoring config must be a YAML mapping")?;
    let import_order_key = serde_yaml::Value::String("import_order".to_string());
    let import_order = mapping
        .entry(import_order_key)
        .or_insert_with(|| serde_yaml::Value::Mapping(serde_yaml::Mapping::new()))
        .as_mapping_mut()
        .context("import_order must be a mapping")?;
    import_order.insert(
        serde_yaml::Value::String(chunk_id.to_string()),
        serde_yaml::to_value(priority)?,
    );
    Ok(serde_yaml::to_string(&config_value)?.into_bytes())
}

fn parse_authoring_config(bytes: &[u8]) -> Result<(AuthoringConfig, serde_yaml::Value)> {
    let value: serde_yaml::Value = serde_yaml::from_slice(bytes)?;
    let config = AuthoringConfig::deserialize(&value).context("parsing authoring config")?;
    Ok((config, value))
}

/// Read routing policy from provenance-verified authoring configuration bytes.
/// Uses the same schema as compilation, without reopening an unchecked file.
pub fn unassigned_mode_from_config(bytes: &[u8], chunk_id: &str) -> Result<UnassignedMode> {
    let (mut config, _) = parse_authoring_config(bytes)?;
    config
        .unassigned_mode
        .remove(chunk_id)
        .with_context(|| format!("tree config has no unassigned_mode for graph chunk {chunk_id:?}"))
}

/// The authored YAML subtrees that belong to one graph chunk. A graph-backed
/// edit must not resolve selectors from other chunks against this graph.
#[derive(Debug, Clone)]
pub struct ModuleTreeScope {
    roots: Vec<PathBuf>,
}

impl ModuleTreeScope {
    /// Return the graph chunks configured by this authoring tree.
    ///
    /// When `module_roots` is omitted, the whole tree belongs to
    /// `main_chunk_id`. When it is present, only chunk ids named by those
    /// roots are configured; `main_chunk_id` does not implicitly add a
    /// separate scope.
    pub fn configured_chunk_ids(config_path: &Path) -> Result<BTreeSet<String>> {
        Ok(graph_module_roots(config_path)?.into_keys().collect())
    }

    pub fn from_config(config_path: &Path, chunk_id: &str) -> Result<Self> {
        let roots = graph_module_roots(config_path)?
            .remove(chunk_id)
            .with_context(|| {
                format!("tree config has no module root for graph chunk {chunk_id:?}")
            })?;
        Ok(Self { roots })
    }

    pub fn roots(&self) -> &[PathBuf] {
        &self.roots
    }

    pub fn contains(&self, path: &Path) -> bool {
        self.roots.iter().any(|root| path.starts_with(root))
    }

    /// Canonicalize only the logical module suffix. The tree-root prefix is
    /// an exact filesystem path from `module_roots`, not a logical module name.
    pub fn canonical_destination(&self, raw: &str) -> Result<String> {
        let path = Path::new(raw);
        if path.is_absolute() || raw.contains('\\') {
            bail!("invalid destination module path {raw:?}");
        }
        ModulePath::parse(raw, "")
            .with_context(|| format!("invalid destination module path {raw:?}"))?;
        for root in &self.roots {
            if let Ok(suffix) = path.strip_prefix(root) {
                let suffix = suffix
                    .to_str()
                    .context("destination module path is not UTF-8")?;
                let suffix = ModulePath::parse(suffix, "")
                    .with_context(|| format!("invalid destination module path {raw:?}"))?;
                return Ok(if root.as_os_str().is_empty() {
                    suffix.as_str().to_string()
                } else {
                    format!("{}/{}", root.display(), suffix.as_str())
                });
            }
        }
        bail!(
            "destination module {raw:?} is outside the configured module roots for this chunk: {:?}",
            self.roots
        )
    }

    pub fn logical_destination<'a>(&self, destination: &'a str) -> Result<&'a str> {
        let path = Path::new(destination);
        for root in &self.roots {
            if let Ok(suffix) = path.strip_prefix(root) {
                return suffix
                    .to_str()
                    .context("destination module path is not UTF-8");
            }
        }
        bail!("destination module {destination:?} is outside this chunk's module roots")
    }
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct AuthoringInputs {
    root: PathBuf,
    js_list_path: PathBuf,
    #[serde(default)]
    embedded_loaders_path: Option<PathBuf>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct BrowserHarnessPolicy {
    asset_summary_path: PathBuf,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct VendorMarksFile {
    #[serde(default)]
    vendor_marks: Vec<VendorMarkSource>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct VendorMarkSource {
    chunk_path: String,
    identity: String,
    level: VendorLevelSource,
    #[serde(default)]
    package: Option<String>,
    #[serde(default)]
    version: Option<String>,
    #[serde(default)]
    subpath: Option<String>,
    #[serde(default)]
    wrapper_shape: Option<WrapperShape>,
    /// `swap`-only: upstream named exports asserted as aliases of the
    /// package default (see `spec::vendor_marks::SwapMark::default_export_aliases`).
    #[serde(default)]
    default_export_aliases: Vec<String>,
    /// `partial_swap` / `bundled_partial_swap`: per-package upstream
    /// coordinates. Bundled swaps also require `bundle_export`.
    #[serde(default)]
    packages: Option<BTreeMap<String, VendorPackageSource>>,
    /// `partial_swap` / `bundled_partial_swap`: per-chunk-export
    /// upstream-export mapping.
    #[serde(default)]
    symbols: Option<BTreeMap<String, PartialSwapSymbol>>,
    /// `bundled_partial_swap`-only: caller-supplied ESM bundle blob.
    #[serde(default)]
    bundle: Option<BundledPartialSwapBundle>,
}

#[derive(Debug, Clone, Copy, Deserialize)]
#[serde(rename_all = "snake_case")]
enum VendorLevelSource {
    Swap,
    PartialSwap,
    BundledPartialSwap,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct VendorPackageSource {
    version: String,
    subpath: String,
    #[serde(default)]
    namespace: Option<String>,
    #[serde(default)]
    bundle_export: Option<String>,
}

pub fn compile_spec_tree(options: &CompileSpecTreeOptions) -> Result<TransformSpec> {
    Ok(compile_spec_tree_with_roots(options)?.0)
}

/// Compile the tree and retain its graph scope from the same config parse.
pub fn compile_spec_tree_with_roots(
    options: &CompileSpecTreeOptions,
) -> Result<(TransformSpec, BTreeMap<String, Vec<PathBuf>>)> {
    let LoadedTree {
        config,
        roots,
        logical_modules,
        vendor,
    } = load_tree(
        &options.config_path,
        &options.modules_root,
        &options.vendor_marks_path,
        options.source_root.as_deref(),
    )?;
    if let Some(chunk) = config.startup_phases.keys().next() {
        bail!(
            "{chunk}: `startup_phases:` plans need the operations CLI; the transform pipeline cannot honour them"
        );
    }
    let source_root = options.source_root.as_deref();
    let inputs = resolve_inputs(config.inputs, source_root);
    let input_root = inputs.input_root.clone();
    let layout = DebundleOutputLayout::new(&options.out_root);
    let spec = TransformSpec {
        host_behavior: config.host_behavior,
        program_premises: config.program_premises,
        inputs,
        vendor,
        logical_modules,
        chunk_renames: config.chunk_renames,
        import_order: config.import_order,
        chunk_imports: config.chunk_imports,
        unassigned_mode: config.unassigned_mode,
        chunk_analysis_options: config.chunk_analysis_options,
        chunk_export_purity: config.chunk_export_purity,
        swap_vendor_chunks: SwapVendorChunksConfig {
            output_manifest_path: Some(layout.vendor_swaps_report()),
            output_wrapper_dir: Some(layout.app_root().join("vendors/generated")),
            write: true,
        },
        materialize_logical_modules: MaterializeLogicalModulesConfig {
            file: None,
            prune_other_chunks: false,
            report_out_dir: Some(layout.tree_root()),
            target_dir: String::new(),
        },
        write_js_tree: config.write_js_tree.then(|| WriteJsTreeConfig {
            out_dir: options.out_root.clone(),
        }),
        emit_browser_harness: config.browser_harness.map(|browser_harness| {
            EmitBrowserHarnessConfig {
                asset_summary_path: source_path(source_root, browser_harness.asset_summary_path),
                out_dir: options.out_root.clone(),
                snapshot_root: input_root,
            }
        }),
    };
    Ok((spec, roots))
}

/// Load the same authored tree for selector resolution without binding output
/// paths or realizing its startup phases.
pub fn compile_placement_tree(
    config_path: &Path,
    modules_root: &Path,
    vendor_marks_path: &Path,
    source_root: Option<&Path>,
) -> Result<PlacementSpec> {
    let LoadedTree {
        config,
        logical_modules,
        ..
    } = load_tree(config_path, modules_root, vendor_marks_path, source_root)?;
    let chunks = spec::materialized_chunks(
        &logical_modules,
        &config.unassigned_mode,
        &config.chunk_renames,
    );
    Ok(PlacementSpec {
        inputs: resolve_inputs(config.inputs, source_root),
        logical_modules,
        import_order: config.import_order,
        chunk_imports: config.chunk_imports,
        unassigned_mode: config.unassigned_mode,
        chunks,
        file: None,
    })
}

fn resolve_inputs(inputs: AuthoringInputs, source_root: Option<&Path>) -> LoadJsChunksArgs {
    LoadJsChunksArgs {
        input_root: source_path(source_root, inputs.root),
        js_list_path: source_path(source_root, inputs.js_list_path),
        embedded_loaders_path: inputs
            .embedded_loaders_path
            .map(|path| source_path(source_root, path)),
    }
}

struct LoadedTree {
    config: AuthoringConfig,
    roots: BTreeMap<String, Vec<PathBuf>>,
    logical_modules: BTreeMap<String, BTreeMap<String, LogicalModule>>,
    vendor: BTreeMap<String, VendorMark>,
}

fn load_tree(
    config_path: &Path,
    modules_root: &Path,
    vendor_marks_path: &Path,
    source_root: Option<&Path>,
) -> Result<LoadedTree> {
    let config: AuthoringConfig = read_yaml(config_path)?;
    let roots = module_roots_from_config(&config)?;
    let logical_modules = load_logical_modules(modules_root, &roots)?;
    spec::validate_module_imports(&logical_modules).map_err(anyhow::Error::msg)?;
    let vendor = vendor_map(
        read_yaml::<VendorMarksFile>(vendor_marks_path)?.vendor_marks,
        source_root,
    )?;
    Ok(LoadedTree {
        config,
        roots,
        logical_modules,
        vendor,
    })
}

pub fn graph_module_roots(config_path: &Path) -> Result<BTreeMap<String, Vec<PathBuf>>> {
    let config: AuthoringConfig = read_yaml(config_path)?;
    module_roots_from_config(&config)
}

fn module_roots_from_config(config: &AuthoringConfig) -> Result<BTreeMap<String, Vec<PathBuf>>> {
    validate_module_roots(&config.module_roots)?;
    let mut roots: BTreeMap<String, Vec<PathBuf>> = BTreeMap::new();
    if config.module_roots.is_empty() {
        roots.insert(config.main_chunk_id.clone(), vec![PathBuf::new()]);
    } else {
        for (root, chunk) in &config.module_roots {
            roots.entry(chunk.clone()).or_default().push(root.clone());
        }
    }
    Ok(roots)
}

/// Snapshot relocation preserves input bytes, so embedded source paths must
/// resolve through the new source root rather than an original absolute path.
pub fn require_relative_source_paths(options: &CompileSpecTreeOptions) -> Result<()> {
    let config: AuthoringConfig = read_yaml(&options.config_path)?;
    let vendor: VendorMarksFile = read_yaml(&options.vendor_marks_path)?;
    let mut paths = vec![config.inputs.root, config.inputs.js_list_path];
    paths.extend(config.inputs.embedded_loaders_path);
    if let Some(browser) = config.browser_harness {
        paths.push(browser.asset_summary_path);
    }
    paths.extend(
        vendor
            .vendor_marks
            .into_iter()
            .filter_map(|mark| mark.bundle.map(|bundle| bundle.path)),
    );
    for path in paths {
        if path.is_absolute() {
            bail!(
                "snapshot cannot relocate embedded absolute source path {}; use a path relative to --tree-source-root",
                path.display()
            );
        }
    }
    Ok(())
}

fn source_path(source_root: Option<&Path>, path: PathBuf) -> PathBuf {
    if path.is_absolute() {
        path
    } else if let Some(root) = source_root {
        root.join(path)
    } else {
        path
    }
}

fn read_yaml<T: for<'de> Deserialize<'de>>(path: &Path) -> Result<T> {
    let yaml = graph_provenance::read_to_string(path)?;
    // Typed map fields can overwrite duplicate YAML keys. serde_yaml's Value
    // mapping visitor rejects duplicates recursively and keeps a source location.
    let _: serde_yaml::Value =
        serde_yaml::from_str(&yaml).with_context(|| format!("parsing {}", path.display()))?;
    serde_yaml::from_str(&yaml).with_context(|| format!("parsing {}", path.display()))
}

fn load_logical_modules(
    modules_root: &Path,
    roots_by_chunk: &BTreeMap<String, Vec<PathBuf>>,
) -> Result<BTreeMap<String, BTreeMap<String, LogicalModule>>> {
    let mut out = BTreeMap::new();
    for (chunk, roots) in roots_by_chunk {
        let mut modules = BTreeMap::new();
        for tree in roots {
            let mut directory = modules_root.to_owned();
            directory.extend(tree.components());
            let files = collect_module_files(&directory).with_context(|| {
                format!(
                    "loading module root {} for chunk {chunk:?}",
                    directory.display()
                )
            })?;
            for file in files {
                let path = module_path_from_file(&file, &directory);
                let module = read_module_file(&file)?;
                if let Some((first, _)) = modules.insert(path.clone(), (tree, module)) {
                    bail!(
                        "module_roots entries `{}` and `{}` both define module `{}` of chunk `{}`",
                        first.display(),
                        tree.display(),
                        path,
                        chunk,
                    );
                }
            }
        }
        if !modules.is_empty() {
            out.insert(
                chunk.clone(),
                modules
                    .into_iter()
                    .map(|(path, (_, module))| (path, module))
                    .collect(),
            );
        }
    }
    Ok(out)
}

/// Roots are normalized relative paths and no tree contains another, so a
/// module file belongs to exactly one tree. Several trees may name one chunk.
fn validate_module_roots(module_roots: &BTreeMap<PathBuf, String>) -> Result<()> {
    for (root, chunk_id) in module_roots {
        if root.as_os_str().is_empty()
            || root.is_absolute()
            || root
                .components()
                .any(|component| !matches!(component, std::path::Component::Normal(_)))
        {
            bail!(
                "module_roots entry `{}` must be a non-empty normalized relative path",
                root.display()
            );
        }
        if chunk_id.is_empty() {
            bail!(
                "module_roots entry `{}` names an empty chunk id",
                root.display()
            );
        }
    }
    for root in module_roots.keys() {
        if let Some(parent) = root
            .ancestors()
            .skip(1)
            .find(|ancestor| module_roots.contains_key(*ancestor))
        {
            bail!(
                "module_roots entries `{}` and `{}` overlap",
                parent.display(),
                root.display()
            );
        }
    }
    Ok(())
}

fn vendor_map(
    sources: Vec<VendorMarkSource>,
    source_root: Option<&Path>,
) -> Result<BTreeMap<String, VendorMark>> {
    // Multiple vendor marks on the same `chunk_path` would silently clobber
    // each other in the resulting `BTreeMap`. The downstream consumers
    // (the vendor resolution plan and everything it feeds) only
    // see the survivor, so the dropped entries' packages and symbols never
    // make it into the importmap or the rewriter — the spec author sees a
    // green build but only one of the two marks actually takes effect.
    // Bail with a clear message instead. If a chunk genuinely needs two
    // partial-swap clusters, merge them into one entry (union of
    // `packages` + `symbols`).
    let mut out: BTreeMap<String, VendorMark> = BTreeMap::new();
    for source in sources {
        let chunk_path = source.chunk_path.clone();
        let identity = source.identity.clone();
        let level = source.into_vendor_level(source_root)?;
        if let Some(prior) = out.get(&chunk_path) {
            bail!(
                "vendor_marks: duplicate chunk_path `{chunk_path}` (first entry: {}, second entry: {identity}). \
                 Merge the two entries into one — multiple marks on the same chunk silently clobber each other.",
                prior.identity,
            );
        }
        out.insert(chunk_path, VendorMark { identity, level });
    }
    Ok(out)
}

impl VendorMarkSource {
    fn into_vendor_level(mut self, source_root: Option<&Path>) -> Result<VendorLevel> {
        match self.level {
            VendorLevelSource::Swap => {
                self.ensure_no_partial_swap_payload()?;
                Ok(VendorLevel::Swap(SwapMark {
                    package: self.package.with_context(|| {
                        format!("vendor mark {} missing package", self.chunk_path)
                    })?,
                    version: self.version.with_context(|| {
                        format!("vendor mark {} missing version", self.chunk_path)
                    })?,
                    subpath: self.subpath.with_context(|| {
                        format!("vendor mark {} missing subpath", self.chunk_path)
                    })?,
                    wrapper_shape: self.wrapper_shape,
                    default_export_aliases: self.default_export_aliases,
                }))
            }
            VendorLevelSource::PartialSwap => {
                self.ensure_no_swap_payload()?;
                let (packages, symbols) = self.into_partial_tables(
                    "partial_swap",
                    VendorPackageSource::into_partial_swap_package,
                )?;
                Ok(VendorLevel::PartialSwap(PartialSwapMark {
                    packages,
                    symbols,
                }))
            }
            VendorLevelSource::BundledPartialSwap => {
                self.ensure_no_swap_payload()?;
                let bundle = self.bundle.take().with_context(|| {
                    format!(
                        "vendor mark {} (bundled_partial_swap) missing `bundle`",
                        self.chunk_path
                    )
                })?;
                let (packages, symbols) = self.into_partial_tables(
                    "bundled_partial_swap",
                    VendorPackageSource::into_bundled_partial_swap_package,
                )?;
                Ok(VendorLevel::BundledPartialSwap(BundledPartialSwapMark {
                    bundle: BundledPartialSwapBundle {
                        path: source_path(source_root, bundle.path),
                    },
                    packages,
                    symbols,
                }))
            }
        }
    }

    fn into_partial_tables<P>(
        self,
        level: &str,
        compile_package: fn(VendorPackageSource, &str) -> Result<P>,
    ) -> Result<(BTreeMap<String, P>, BTreeMap<String, PartialSwapSymbol>)> {
        let path = &self.chunk_path;
        let packages = self
            .packages
            .with_context(|| format!("vendor mark {path} ({level}) missing `packages`"))?;
        let symbols = self
            .symbols
            .with_context(|| format!("vendor mark {path} ({level}) missing `symbols`"))?;
        for (chunk_export, symbol) in &symbols {
            if !packages.contains_key(&symbol.package) {
                bail!(
                    "vendor mark {path} ({level}) symbol {chunk_export} references unknown package `{}`",
                    symbol.package
                );
            }
        }
        let packages = packages
            .into_iter()
            .map(|(name, package)| Ok((name, compile_package(package, path)?)))
            .collect::<Result<_>>()?;
        Ok((packages, symbols))
    }

    fn ensure_no_swap_payload(&self) -> Result<()> {
        if self.package.is_some()
            || self.version.is_some()
            || self.subpath.is_some()
            || self.wrapper_shape.is_some()
            || !self.default_export_aliases.is_empty()
        {
            bail!(
                "vendor mark {} has swap-only fields but level is not swap",
                self.chunk_path
            );
        }
        Ok(())
    }

    fn ensure_no_partial_swap_payload(&self) -> Result<()> {
        if self.packages.is_some() || self.symbols.is_some() || self.bundle.is_some() {
            bail!(
                "vendor mark {} has partial-swap-only fields (`bundle`/`packages`/`symbols`) but level is not partial_swap or bundled_partial_swap",
                self.chunk_path
            );
        }
        Ok(())
    }
}

impl VendorPackageSource {
    fn into_partial_swap_package(self, chunk_path: &str) -> Result<PartialSwapPackage> {
        if self.bundle_export.is_some() {
            bail!(
                "vendor mark {chunk_path} (partial_swap) package has bundled_partial_swap-only field `bundle_export`"
            );
        }
        Ok(PartialSwapPackage {
            version: self.version,
            subpath: self.subpath,
            namespace: self.namespace,
        })
    }

    fn into_bundled_partial_swap_package(
        self,
        chunk_path: &str,
    ) -> Result<BundledPartialSwapPackage> {
        let bundle_export = self.bundle_export.with_context(|| {
            format!(
                "vendor mark {chunk_path} (bundled_partial_swap) package missing `bundle_export`"
            )
        })?;
        Ok(BundledPartialSwapPackage {
            version: self.version,
            subpath: self.subpath,
            bundle_export,
            namespace: self.namespace,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;

    fn write_file(path: &Path, body: &str) {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).unwrap();
        }
        fs::write(path, body).unwrap();
    }

    fn fixture(root: &Path) -> CompileSpecTreeOptions {
        let config = root.join("spec_config.yaml");
        let modules = root.join("modules");
        let vendor_marks = root.join("sources/vendor/vendor_marks.yaml");
        write_file(
            &config,
            r#"main_chunk_id: static/main
inputs:
  root: snapshots/test
  js_list_path: extracted/js-files.txt
browser_harness:
  asset_summary_path: extracted/asset-summary.json
unassigned_mode:
  static/main:
    kind: inline_in_entry
import_order:
  static/main: []
chunk_renames:
  static/main:
    members:
      - name: PatchedThing
        selector:
          binding:
            name: d
            kind: function_declaration
"#,
        );
        write_file(
            &vendor_marks,
            r#"vendor_marks:
  - level: swap
    chunk_path: static/vendor.js
    identity: example
    package: pkg
    version: 1.2.3
    subpath: dist/index.js
    wrapper_shape: named_from_module_default
"#,
        );
        write_file(
            &modules.join("ui/active.yaml"),
            r#"members:
  - name: No
    selector:
      binding:
        name: No
        kind: variable_declarator
"#,
        );
        CompileSpecTreeOptions {
            config_path: config,
            modules_root: modules,
            vendor_marks_path: vendor_marks,
            source_root: None,
            out_root: PathBuf::from("out/override"),
        }
    }

    /// Writes `config`, an empty `modules` root and no vendor marks under
    /// `root`, and returns the options that compile them.
    fn write_config_tree(root: &Path, config: &str) -> CompileSpecTreeOptions {
        let options = CompileSpecTreeOptions {
            config_path: root.join("spec_config.yaml"),
            modules_root: root.join("modules"),
            vendor_marks_path: root.join("vendor_marks.yaml"),
            source_root: None,
            out_root: root.join("out"),
        };
        write_file(&options.config_path, config);
        fs::create_dir_all(&options.modules_root).unwrap();
        write_file(&options.vendor_marks_path, "vendor_marks: []\n");
        options
    }

    #[test]
    fn placement_inputs_match_compiled_transform() {
        let temp = tempfile::tempdir().unwrap();
        let mut options = fixture(temp.path());
        options.source_root = Some(temp.path().to_owned());
        let expected: PlacementSpec = compile_spec_tree(&options).unwrap().into();
        let actual = compile_placement_tree(
            &options.config_path,
            &options.modules_root,
            &options.vendor_marks_path,
            options.source_root.as_deref(),
        )
        .unwrap();
        assert_eq!(
            serde_yaml::to_value(&actual.inputs).unwrap(),
            serde_yaml::to_value(&expected.inputs).unwrap()
        );
        assert_eq!(
            serde_yaml::to_value(&actual.logical_modules).unwrap(),
            serde_yaml::to_value(&expected.logical_modules).unwrap()
        );
        assert_eq!(actual.import_order, expected.import_order);
        assert_eq!(
            serde_yaml::to_value(&actual.unassigned_mode).unwrap(),
            serde_yaml::to_value(&expected.unassigned_mode).unwrap()
        );
        assert_eq!(actual.chunks, expected.chunks);
        assert_eq!(actual.file, expected.file);
    }

    #[test]
    fn placement_accepts_startup_phases_and_transform_refuses_them() {
        let temp = tempfile::tempdir().unwrap();
        let options = fixture(temp.path());
        let config = fs::read_to_string(&options.config_path).unwrap();
        write_file(
            &options.config_path,
            &format!(
                "{config}startup_phases:\n  static/main:\n    colocate: [{{first: 1, last: 3}}]\n    retained: {{first: 4, last: 6}}\n"
            ),
        );

        let placement = compile_placement_tree(
            &options.config_path,
            &options.modules_root,
            &options.vendor_marks_path,
            None,
        )
        .unwrap();
        assert!(placement.logical_modules["static/main"].contains_key("ui/active"));

        let error = compile_spec_tree(&options).unwrap_err();
        assert!(
            error
                .to_string()
                .contains("static/main: `startup_phases:` plans need the operations CLI"),
            "{error:#}"
        );
    }

    #[test]
    fn startup_phase_schema_remains_strict() {
        let config =
            "main_chunk_id: main\ninputs: {root: ., js_list_path: js.txt}\nunassigned_mode: {}\n";
        for (options, expected) in [
            ("{unknown: true}", "unknown field `unknown`"),
            ("{retained: {first: -1, last: 1}}", "invalid value"),
            ("{colocate: [{first: 3, last: 1}]}", "reversed range"),
            (
                "{retained: {first: 1, last: 3, unknown: true}}",
                "unknown field `unknown`",
            ),
        ] {
            let yaml = format!("{config}startup_phases: {{main: {options}}}\n");
            let error = parse_authoring_config(yaml.as_bytes()).unwrap_err();
            assert!(format!("{error:#}").contains(expected), "{error:#}");
        }
    }

    #[test]
    fn configured_chunk_ids_use_main_or_module_root_values() {
        let temp = tempfile::tempdir().unwrap();
        let config = temp.path().join("spec_config.yaml");
        write_file(
            &config,
            "main_chunk_id: cli\ninputs:\n  root: snapshot\n  js_list_path: extracted/js-files.txt\nunassigned_mode:\n  cli: { kind: inline_in_entry }\n",
        );
        assert_eq!(
            ModuleTreeScope::configured_chunk_ids(&config).unwrap(),
            BTreeSet::from(["cli".to_string()])
        );

        write_file(
            &config,
            "main_chunk_id: ignored\nmodule_roots:\n  cli: cli\n  print: print\n  shared: print\ninputs:\n  root: snapshot\n  js_list_path: extracted/js-files.txt\nunassigned_mode:\n  cli: { kind: inline_in_entry }\n  print: { kind: catchall_file, target: residual/print }\n",
        );
        assert_eq!(
            ModuleTreeScope::configured_chunk_ids(&config).unwrap(),
            BTreeSet::from(["cli".to_string(), "print".to_string()])
        );
    }

    #[test]
    fn update_chunk_import_order_replaces_only_its_chunk_entry() {
        let bytes = br#"
main_chunk_id: static/main
module_roots:
  chunks/main: static/main
inputs:
  root: snapshots/test
  js_list_path: extracted/js-files.txt
host_behavior:
  note: host audit
program_premises:
  note: program audit
unassigned_mode:
  static/main:
    kind: inline_in_entry
chunk_analysis_options:
  static/main:
    local_property_effects: true
import_order:
  static/main: [Core/Runtime, utils/date]
  empty: []
startup_phases:
  static/main:
    colocate: [{first: 1, last: 3}]
    retained: {first: 4, last: 6}
"#;
        let mut original_value: serde_yaml::Value = serde_yaml::from_slice(bytes).unwrap();
        let priority = vec![ModulePath::parse("new/owner", "").unwrap()];
        let updated = update_chunk_import_order(bytes, "static/main", priority).unwrap();

        let (_, mut updated_value) = parse_authoring_config(&updated).unwrap();
        let import_order_key = serde_yaml::Value::String("import_order".to_string());
        assert_eq!(
            updated_value
                .as_mapping_mut()
                .unwrap()
                .remove(&import_order_key),
            Some(serde_yaml::from_str("{static/main: [new/owner], empty: []}").unwrap())
        );
        original_value
            .as_mapping_mut()
            .unwrap()
            .remove(&import_order_key);
        assert_eq!(updated_value, original_value);
    }

    #[test]
    fn single_chunk_tree_compiles_canonical_chunk_renames() {
        let temp = tempfile::tempdir().unwrap();
        let spec = compile_spec_tree(&fixture(temp.path())).unwrap();

        assert!(spec.logical_modules["static/main"].contains_key("ui/active"));
        assert!(spec.import_order["static/main"].is_empty());
        assert_eq!(
            spec.logical_modules["static/main"]["ui/active"].members[0]
                .name
                .as_deref(),
            Some("No")
        );
        assert_eq!(
            spec.chunk_renames["static/main"].members[0].name.as_deref(),
            Some("PatchedThing")
        );
        assert_eq!(
            spec.swap_vendor_chunks
                .output_manifest_path
                .as_deref()
                .unwrap(),
            Path::new("out/override/reports/vendor_swaps.json")
        );
        assert_eq!(spec.vendor["static/vendor.js"].identity, "example");
        assert!(spec.emit_browser_harness.is_some());
    }

    #[test]
    fn chunk_import_order_config_remains_strict() {
        let bytes = br#"
main_chunk_id: main
inputs:
  root: snapshot
  js_list_path: js.txt
unassigned_mode:
  main: {kind: inline_in_entry}
unknown: true
"#;
        assert!(update_chunk_import_order(bytes, "main", Vec::new()).is_err());
    }

    #[test]
    fn compiles_multiple_chunk_module_roots_into_one_flat_spec() {
        let temp = tempfile::tempdir().unwrap();
        let options = write_config_tree(
            temp.path(),
            r#"main_chunk_id: cli
module_roots:
  chunks/cli: cli
  chunks/print: print
  shared/print: print
inputs:
  root: snapshot
  js_list_path: extracted/js-files.txt
unassigned_mode:
  cli:
    kind: inline_in_entry
  print:
    kind: catchall_file
    target: residual/print
"#,
        );
        let modules = &options.modules_root;
        write_file(
            &modules.join("chunks/cli/runtime/session.yaml"),
            r#"source_matches:
  - match: |
      function selectedCli() {
        return "cli";
      }
    bindings: [selectedCli]
"#,
        );
        write_file(
            &modules.join("chunks/print/protocol/stream.yaml"),
            r#"members:
  - name: StructuredStream
    selector:
      binding:
        name: minifiedStream
        kind: class_declaration
"#,
        );
        write_file(
            &modules.join("shared/print/protocol/routing.yaml"),
            "members: [{ name: Routing, selector: { binding: { name: minifiedRouting } } }]\n",
        );
        write_file(
            &modules.join("not_mapped.yaml"),
            "members: [{ selector: { binding: { name: ignored } } }]\n",
        );

        let spec = compile_spec_tree(&options).unwrap();

        assert_eq!(spec.logical_modules.len(), 2);
        assert_eq!(
            spec.logical_modules
                .values()
                .map(BTreeMap::len)
                .sum::<usize>(),
            3
        );
        assert!(spec.logical_modules["cli"].contains_key("runtime/session"));
        assert!(spec.logical_modules["print"].contains_key("protocol/stream"));
        assert!(spec.logical_modules["print"].contains_key("protocol/routing"));
        assert_eq!(
            spec.logical_modules["cli"]["runtime/session"].source_matches[0].bindings[0].local(),
            "selectedCli"
        );
        assert!(matches!(
            spec.unassigned_mode["cli"],
            UnassignedMode::InlineInEntry
        ));
        assert_eq!(
            spec.unassigned_mode["print"],
            UnassignedMode::CatchallFile {
                target: Some("residual/print".to_string())
            }
        );
    }

    #[test]
    fn rejects_invalid_multi_chunk_module_roots() {
        let cases = [
            (
                "overlap",
                "  chunks: cli\n  chunks/print: print\n",
                "overlap",
            ),
            (
                "traversal",
                "  ../outside: cli\n  chunks/print: print\n",
                "normalized relative path",
            ),
            (
                "absolute",
                "  /tmp/cli: cli\n  chunks/print: print\n",
                "normalized relative path",
            ),
            (
                "empty root",
                "  '': cli\n  chunks/print: print\n",
                "normalized relative path",
            ),
            (
                "empty chunk",
                "  chunks/cli: ''\n  chunks/print: print\n",
                "empty chunk id",
            ),
        ];

        for (case, module_roots, expected) in cases {
            let temp = tempfile::tempdir().unwrap();
            let options = write_config_tree(
                temp.path(),
                &format!(
                    "main_chunk_id: cli\nmodule_roots:\n{module_roots}inputs:\n  root: snapshot\n  js_list_path: extracted/js-files.txt\nunassigned_mode:\n  cli: {{ kind: inline_in_entry }}\n  print: {{ kind: inline_in_entry }}\n"
                ),
            );

            let error = compile_spec_tree(&options).expect_err(case);
            let message = format!("{error:#}");
            assert!(
                message.contains(expected),
                "{case}: expected `{expected}` in `{message}`"
            );
        }
    }

    #[test]
    fn rejects_one_module_path_in_two_trees_of_a_chunk() {
        let temp = tempfile::tempdir().unwrap();
        let options = write_config_tree(
            temp.path(),
            "main_chunk_id: cli\nmodule_roots:\n  left: cli\n  right: cli\ninputs:\n  root: snapshot\n  js_list_path: extracted/js-files.txt\nunassigned_mode:\n  cli: { kind: inline_in_entry }\n",
        );
        for tree in ["left", "right"] {
            write_file(
                &options.modules_root.join(tree).join("shared.yaml"),
                "members: []\n",
            );
        }

        let error = compile_spec_tree(&options).unwrap_err();
        assert!(
            format!("{error:#}").contains(
                "module_roots entries `left` and `right` both define module `shared` of chunk `cli`"
            ),
            "{error:#}"
        );
    }

    #[test]
    fn resolves_config_source_paths_against_source_root() {
        let temp = tempfile::tempdir().unwrap();
        let mut options = fixture(temp.path());
        options.source_root = Some(PathBuf::from("/execroot"));

        let spec = compile_spec_tree(&options).unwrap();

        assert_eq!(
            spec.inputs.input_root,
            Path::new("/execroot/snapshots/test")
        );
        assert_eq!(
            spec.inputs.js_list_path,
            Path::new("/execroot/extracted/js-files.txt")
        );
        assert_eq!(
            spec.emit_browser_harness.unwrap().asset_summary_path,
            Path::new("/execroot/extracted/asset-summary.json")
        );
    }

    #[test]
    fn omits_browser_harness_when_not_configured() {
        let temp = tempfile::tempdir().unwrap();
        let options = write_config_tree(
            temp.path(),
            r#"main_chunk_id: static/main
inputs:
  root: snapshots/test
  js_list_path: extracted/js-files.txt
unassigned_mode:
  static/main:
    kind: inline_in_entry
"#,
        );

        let spec = compile_spec_tree(&options).unwrap();

        assert!(spec.emit_browser_harness.is_none());
        assert!(spec.write_js_tree.is_none());
    }

    #[test]
    fn rejects_duplicate_vendor_chunk_path() {
        let temp = tempfile::tempdir().unwrap();
        let options = fixture(temp.path());
        write_file(
            &options.vendor_marks_path,
            r#"vendor_marks:
  - level: partial_swap
    chunk_path: static/vendor.js
    identity: first cluster
    packages:
      pkg-a:
        version: 1.0.0
        subpath: index.js
    symbols:
      a: { package: pkg-a, kind: namespace }
  - level: partial_swap
    chunk_path: static/vendor.js
    identity: second cluster
    packages:
      pkg-b:
        version: 2.0.0
        subpath: index.js
    symbols:
      b: { package: pkg-b, kind: namespace }
"#,
        );
        let err = compile_spec_tree(&options).unwrap_err();
        let msg = format!("{err:#}");
        assert!(
            msg.contains("duplicate chunk_path `static/vendor.js`"),
            "expected duplicate-chunk_path error, got: {msg}",
        );
        assert!(
            msg.contains("first cluster"),
            "missing first identity: {msg}"
        );
        assert!(
            msg.contains("second cluster"),
            "missing second identity: {msg}"
        );
    }
}

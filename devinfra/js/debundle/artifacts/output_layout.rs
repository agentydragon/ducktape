use std::path::{Path, PathBuf};

pub const APP_DIR: &str = "app";
pub const REPORTS_DIR: &str = "reports";
pub const TREE_DIR: &str = "tree";

pub const VENDOR_SWAPS_REPORT: &str = "vendor_swaps.json";

#[derive(Debug, Clone)]
pub struct DebundleOutputLayout {
    root: PathBuf,
}

impl DebundleOutputLayout {
    pub fn new(root: impl Into<PathBuf>) -> Self {
        Self { root: root.into() }
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    pub fn app_root(&self) -> PathBuf {
        self.root.join(APP_DIR)
    }

    pub fn reports_root(&self) -> PathBuf {
        self.root.join(REPORTS_DIR)
    }

    pub fn tree_root(&self) -> PathBuf {
        self.reports_root().join(TREE_DIR)
    }

    pub fn vendor_swaps_report(&self) -> PathBuf {
        self.reports_root().join(VENDOR_SWAPS_REPORT)
    }
}

from pathlib import Path
from shutil import copytree
from tempfile import TemporaryDirectory

import nltk
import pytest
from python.runfiles import Runfiles


def _refuse_download(*_args: object, **_kwargs: object) -> bool:
    raise RuntimeError("NLTK data must come from the Bazel-fetched repos, not a download")


def pytest_configure(config: pytest.Config) -> None:
    # NLTK refuses data roots another account can write to. Stage the pinned
    # runfiles in an owner-only directory so the archive and runfiles modes
    # do not determine which corpus NLTK accepts.
    corpus_dir = TemporaryDirectory(prefix="nltk-data-")
    config.add_cleanup(corpus_dir.cleanup)
    data_root = Path(corpus_dir.name)
    runfiles_root = Runfiles.CreateOrRaise().root()
    copytree(runfiles_root / "nltk_words/corpora", data_root / "corpora")
    copytree(runfiles_root / "nltk_tagger/taggers", data_root / "taggers")
    for entry in data_root.rglob("*"):
        entry.chmod(0o700 if entry.is_dir() else 0o600)

    # `wordle_env` downloads any corpus it cannot find, which a worker with network access would
    # satisfy silently; refuse, so a path mistake fails the test.
    monkeypatch = pytest.MonkeyPatch()
    monkeypatch.setattr(nltk.data, "path", [str(data_root)])
    monkeypatch.setattr(nltk, "download", _refuse_download)
    config.add_cleanup(monkeypatch.undo)

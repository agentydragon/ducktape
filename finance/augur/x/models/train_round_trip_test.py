"""Round-trip test: train a model offline, write the provider config (VECM embeds its
fitted state directly; state_space writes it to a separate blob), re-load via Pydantic +
`<Model>ProviderConfig.realize_model(...)`, and sample.

This is the public contract the augur server consumes at startup: read
`Config.models`, dispatch via the discriminated union, and
sample without re-fitting from source CSVs."""

from __future__ import annotations

import json
from dataclasses import replace
from pathlib import Path

import pytest
import pytest_bazel
import yaml
from pydantic import TypeAdapter

from finance.augur.fit.data import load_evidence, load_evidence_segments
from finance.augur.fit.evidence_data import ZILLOW_REGIONS, load_exogenous_evidence
from finance.augur.fit.metrics import ScoredHeldOutResult, held_out_predictive_score
from finance.augur.model.conditioning import ObservationUnits
from finance.augur.model.exogenous import ExogenousSamplingRequest, level_series_request_channels
from finance.augur.model.series import HomeValueKey, InflationKey, RentKey
from finance.augur.x.models.provider_config import ProviderConfig
from finance.augur.x.models.state_space import StateSpaceProviderConfig
from finance.augur.x.models.state_space_fit import fit_state_space_artifact
from finance.augur.x.models.train import main as train_main
from finance.augur.x.models.vecm import VecmConfig, VecmModel, VecmProviderConfig
from finance.evidence import sources

_ADAPTER: TypeAdapter[ProviderConfig] = TypeAdapter(ProviderConfig)


@pytest.mark.parametrize("model_label", ["vecm", "state_space"])
@pytest.mark.usefixtures("synthetic_evidence_dir")
def test_train_then_load_and_sample(model_label: str, tmp_path: Path) -> None:
    out_manifest = tmp_path / "exogenous_provider.yaml"
    out_blob = tmp_path / "trained_state_space.json"
    args = ["--model", model_label, "--out-provider-config", str(out_manifest)]
    if model_label == "state_space":
        args.extend(["--out-blob", str(out_blob)])
    train_main(args)

    parsed = _ADAPTER.validate_python(yaml.safe_load(out_manifest.read_text(encoding="utf-8")))
    assert parsed.type == model_label
    if model_label == "vecm":
        assert isinstance(parsed, VecmProviderConfig)
        assert parsed.trained_state.factor_names
        assert parsed.trained_state.params
        assert set(parsed.latest_observations) == set(parsed.trained_state.factor_names)
        assert all(point.source_id and point.units for point in parsed.latest_observations.values())
    else:
        assert isinstance(parsed, StateSpaceProviderConfig)
        assert parsed.trained_artifact_path == out_blob
        assert parsed.conditioning.observations
        artifact = json.loads(out_blob.read_text(encoding="utf-8"))
        assert artifact["schema_version"] == 4
        assert "source_manifest" not in artifact
        assert "prior_manifest" not in artifact
        assert "filtered_log_state_mean" not in artifact
        assert "filtered_log_state_cov" not in artifact

    # Request the input cities independently of what survived training and serialization.
    required = {kind(location_id=loc) for kind in (HomeValueKey, RentKey) for loc in ZILLOW_REGIONS}
    model = parsed.realize_model()
    sampled = model.sample(
        ExogenousSamplingRequest(rollout_seeds=(7, 8), horizon_months=12, **level_series_request_channels(required))
    )
    assert str(sampled.provenance["model_version_id"]).startswith("model_version:")
    if model_label == "vecm":
        assert sampled.levels.series_keys() == required
    else:
        assert sampled.levels.series_keys() >= required
    for key in required:
        assert sampled.level_matrix(key, rollout_count=2, horizon_months=12).shape == (2, 13)


@pytest.mark.usefixtures("missing_october_cpi")
def test_state_space_training_uses_dated_one_month_returns_across_a_cpi_gap(tmp_path: Path) -> None:
    evidence = load_exogenous_evidence()
    september_index = evidence.monthly_return_months.index("2025-09")
    assert evidence.monthly_return_months[september_index + 1] == "2025-12"

    out_manifest = tmp_path / "exogenous_provider.yaml"
    out_blob = tmp_path / "trained_state_space.json"
    train_main(["--model", "state_space", "--out-provider-config", str(out_manifest), "--out-blob", str(out_blob)])

    artifact = json.loads(out_blob.read_text(encoding="utf-8"))
    inflation_index = evidence.series_names.index(InflationKey())
    expected_mu = evidence.monthly_log_returns[:, inflation_index].mean()
    assert artifact["monthly_log_return_mu"][InflationKey().wire_id] == pytest.approx(expected_mu)


@pytest.mark.usefixtures("missing_october_cpi")
def test_gapped_evidence_trains_and_scores_vecm_from_real_dated_levels(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    historical, _ = load_evidence_segments()
    assert historical.gaps[0].missing_months == ("2025-10",)

    transitions = historical.transition_pairs
    train_end = round(len(transitions) * 0.9)
    model = VecmModel(config=VecmConfig(n_iters=5, seed=13))
    model.fit_dated(historical.prefix_through(transitions[train_end - 1][1]))
    scored = held_out_predictive_score(model, historical, train_fraction=0.9)

    assert isinstance(scored, ScoredHeldOutResult)
    assert scored.calendar_coverage is not None
    assert scored.calendar_coverage.gaps[0][2] == ("2025-10",)
    assert scored.held_out_count == len(transitions) - train_end
    assert scored.joint_log_density_per_month == pytest.approx(scored.joint_log_density_total / scored.held_out_count)

    out_manifest = tmp_path / "gapped_vecm_provider.yaml"
    monkeypatch.setattr("finance.augur.x.models.train.VecmConfig", lambda: VecmConfig(n_iters=5, seed=13))
    train_main(["--model", "vecm", "--out-provider-config", str(out_manifest)])
    parsed = _ADAPTER.validate_python(yaml.safe_load(out_manifest.read_text(encoding="utf-8")))
    assert isinstance(parsed, VecmProviderConfig)
    state = parsed.trained_state
    assert state.calendar_gaps[0].missing_months == ("2025-10",)
    assert sum(segment.used_transition_count for segment in state.training_segments) == len(transitions)
    assert state.train_months == historical.months
    assert state.as_of_month == historical.months[-1]
    assert {point.observed_at.strftime("%Y-%m") for point in parsed.latest_observations.values()} == {
        historical.months[-1]
    }
    assert parsed.latest_observations["security:SPY"].units == ObservationUnits.USD_PER_UNIT
    assert parsed.latest_observations["security:SPY"].source_id == f"public:{sources.YAHOO_SPY.provenance_label}"


def test_state_space_fit_rejects_history_from_different_evidence(synthetic_evidence_dir: Path) -> None:
    historical, evidence = load_evidence()
    different_levels = evidence.monthly_level_values.copy()
    different_levels[0, 0] += 0.01
    inconsistent_evidence = replace(evidence, monthly_level_values=different_levels)

    with pytest.raises(ValueError, match="historical levels do not match"):
        fit_state_space_artifact(inconsistent_evidence, historical=historical)


def test_state_space_fit_rejects_returns_inconsistent_with_dated_levels(synthetic_evidence_dir: Path) -> None:
    _, evidence = load_evidence()
    different_returns = evidence.monthly_log_returns.copy()
    different_returns[0, 0] += 0.01
    inconsistent_evidence = replace(evidence, monthly_log_returns=different_returns)

    with pytest.raises(ValueError, match="monthly returns do not match"):
        fit_state_space_artifact(inconsistent_evidence)


if __name__ == "__main__":
    pytest_bazel.main()

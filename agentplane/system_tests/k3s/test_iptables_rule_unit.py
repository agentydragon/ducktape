"""Exercise rule creation with a fake iptables command."""

from pathlib import Path

import pytest
import pytest_bazel

from agentplane.system_tests.k3s.iptables_rule import IptablesCommandError, ensure_rule


def _fake_iptables(tmp_path: Path, monkeypatch: pytest.MonkeyPatch, check_result: int) -> tuple[Path, Path]:
    binary = tmp_path / "iptables"
    log = tmp_path / "commands.log"
    binary.write_text(
        "#!/bin/sh\n"
        'printf "%s\\n" "$*" >> "$IPTABLES_COMMAND_LOG"\n'
        "for argument do\n"
        '  if [ "$argument" = "-C" ]; then exit "$IPTABLES_CHECK_RESULT"; fi\n'
        '  if [ "$argument" = "-A" ]; then exit 0; fi\n'
        "done\n"
        "exit 0\n",
        encoding="utf-8",
    )
    binary.chmod(0o755)
    monkeypatch.setenv("IPTABLES_COMMAND_LOG", str(log))
    monkeypatch.setenv("IPTABLES_CHECK_RESULT", str(check_result))
    return binary, log


@pytest.mark.parametrize(("check_result", "expected_calls"), [(0, 1), (1, 2), (4, 1)])
def test_only_a_missing_rule_is_appended(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, check_result: int, expected_calls: int
) -> None:
    binary, log = _fake_iptables(tmp_path, monkeypatch, check_result)

    if check_result == 4:
        with pytest.raises(IptablesCommandError) as error:
            ensure_rule(binary, table="filter", chain="DUCKTAPE_TEST", rule=("-j", "RETURN"))
        assert error.value.returncode == 4
    else:
        ensure_rule(binary, table="filter", chain="DUCKTAPE_TEST", rule=("-j", "RETURN"))

    commands = log.read_text(encoding="utf-8").splitlines()
    assert len(commands) == expected_calls
    assert commands[0].startswith("-w 5 -t filter -C DUCKTAPE_TEST ")
    if check_result == 1:
        assert commands[1].startswith("-w 5 -t filter -A DUCKTAPE_TEST ")


if __name__ == "__main__":
    pytest_bazel.main()

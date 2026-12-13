"""Integration tests for WorktreeService with real git repositories."""

from pathlib import Path
from unittest.mock import Mock

import pytest
import pytest_bazel
from python.runfiles import Runfiles

from x.wt.server.git_manager import GitManager
from x.wt.server.github_client import GitHubInterface
from x.wt.server.worktree_service import WorktreeService
from x.wt.shared.protocol import HookOutputEvent, HookStream


class TestWorktreeService:
    """Test the WorktreeService with real git repositories."""

    @pytest.fixture
    def make_service(self, repo_factory, config_factory):
        def make(repo_path=None, **minimal_kwargs):
            if repo_path is None:
                repo_path = repo_factory.create_repo()
            config = config_factory(repo_path).minimal(**minimal_kwargs)
            github = Mock(spec=GitHubInterface)
            github.pr_list.return_value = []
            github.pr_search.return_value = []
            github.pr_view.return_value = None
            return WorktreeService(GitManager(config=config), github), config

        return make

    @pytest.fixture
    def service(self, make_service):
        return make_service(
            branch_prefix="test/", upstream_branch="main", github_repo="test-user/test-repo", log_operations=True
        )

    def test_list_worktrees_empty_repo(self, service):
        """Test listing worktrees in empty repository."""
        worktree_service, config = service

        # Fresh repo has no worktrees except main
        result = worktree_service.list_worktrees(config)

        # Should be empty since we filter out the main repo
        assert len(result) == 0

    def test_create_and_list_worktree(self, service):
        """Test creating a worktree and listing it."""
        worktree_service, config = service

        # Create a real worktree
        worktree_path = worktree_service.create_worktree(config, "test-branch")

        # Verify it was created
        assert worktree_path.exists()
        assert worktree_path.name == "test-branch"

        # List worktrees and verify it appears
        result = worktree_service.list_worktrees(config)
        assert len(result) == 1

        name, path, exists = result[0]
        assert name == "test-branch"
        assert path == worktree_path
        assert exists is True

    async def test_worktree_removal(self, service):
        """Test removing a worktree."""
        worktree_service, config = service

        # Create a worktree first
        worktree_path = worktree_service.create_worktree(config, "to-remove")
        assert worktree_path.exists()

        # Remove it (using async method)

        await worktree_service.remove_worktree(config, "to-remove", force=True)

        # Verify it's gone
        assert not worktree_path.exists()

        # List should be empty again
        result = worktree_service.list_worktrees(config)
        assert len(result) == 0

    def test_is_managed_worktree_filtering(self, service):
        """Test worktree filtering logic with real paths."""
        worktree_service, config = service

        # Main repo should not be managed
        main_repo_path = config.main_repo
        assert not worktree_service._is_managed_worktree(main_repo_path, config)

        # Path outside worktrees dir should not be managed
        outside_path = Path("/tmp/outside-worktree")
        assert not worktree_service._is_managed_worktree(outside_path, config)

        # Path inside worktrees dir should be managed
        inside_path = config.worktrees_dir / "valid-worktree"
        assert worktree_service._is_managed_worktree(inside_path, config)

    async def test_post_creation_script_execution(self, repo_factory, make_service):
        """Test post-creation script runner executes and passes expected args."""
        repo_path = repo_factory.create_repo()

        script_path = repo_path / "test_script.sh"
        script_path.write_text((Runfiles.CreateOrRaise().root() / "ducktape/x/wt/testing/post_create.sh").read_text())
        script_path.chmod(0o755)

        service, config = make_service(repo_path=repo_path, post_creation_script=str(script_path))

        worktree_path = service.create_worktree(config, "script-test")

        result = await WorktreeService.run_post_creation_script(script_path, worktree_path)
        assert result.ran
        assert result.exit_code == 0

        output_file = worktree_path / "script_output.txt"
        assert output_file.exists()
        content = output_file.read_text()
        assert str(worktree_path) in content
        args_record = (worktree_path / "args.txt").read_text().strip().split()
        assert f"--worktree_root={worktree_path}" in args_record
        assert f"--worktree_name={worktree_path.name}" in args_record

    @pytest.mark.parametrize("stream", [False, True])
    async def test_hook_output_and_failure(self, tmp_path: Path, stream: bool) -> None:
        script = tmp_path / "hook"
        script.write_text("#!/bin/sh\nprintf '%010000d' 1\nprintf 'failed' >&2\nexit 42\n")
        script.chmod(0o755)
        events: list[HookOutputEvent] = []
        result = await WorktreeService.run_post_creation_script(script, tmp_path, events.append if stream else None)
        output = "1".zfill(10000)
        assert result.exit_code == 42
        assert result.stderr == "failed"
        if stream:
            assert result.streamed
            assert result.stdout == output[-8192:]
            assert "".join(e.output for e in events if e.stream == HookStream.STDOUT) == output
            assert "".join(e.output for e in events if e.stream == HookStream.STDERR) == "failed"
        else:
            assert result.streamed is None
            assert result.stdout == output

    @pytest.mark.parametrize("stream", [False, True])
    async def test_hook_timeout(self, tmp_path: Path, stream: bool) -> None:
        script = tmp_path / "hook"
        script.write_text("#!/bin/sh\nexec sleep 60\n")
        script.chmod(0o755)
        events: list[HookOutputEvent] = []
        result = await WorktreeService.run_post_creation_script(
            script, tmp_path, events.append if stream else None, deadline=0.1
        )
        assert result.ran
        assert result.error == "timeout"
        assert result.timeout_secs == 0.1
        assert result.exit_code is None

    def test_copy_hydrates_when_enabled(self, make_service):
        service, config = make_service(hydrate_worktrees=True)
        src = service.create_worktree(config, "src")
        (src / "untracked.txt").write_text("x")
        dst = service.create_worktree(config, "dst", source_worktree=src)
        assert (dst / "untracked.txt").exists()

    def test_copy_source_cannot_be_the_managed_directory(self, repo_factory, make_service):
        main = repo_factory.create_repo()
        service, config = make_service(repo_path=main, worktrees_dir=str(main))
        with pytest.raises(RuntimeError, match="Managed worktrees directory is the copy source"):
            service.create_worktree(config, "destination", source_worktree=main)
        assert not (main / "destination").exists()
        assert not service.git_manager.branch_exists(f"{config.branch_prefix}destination")

    def test_copy_skips_hydration_when_disabled(self, make_service):
        service, config = make_service(hydrate_worktrees=False)
        src = service.create_worktree(config, "src")
        (src / "untracked.txt").write_text("x")
        dst = service.create_worktree(config, "dst", source_worktree=src)
        assert not (dst / "untracked.txt").exists()

    def test_create_hydrates_when_enabled(self, make_service):
        service, config = make_service(hydrate_worktrees=True)
        dst = service.create_worktree(config, "dst")
        assert (dst / "README.md").exists()

    def test_create_skips_hydration_when_disabled(self, make_service):
        service, config = make_service(hydrate_worktrees=False)
        dst = service.create_worktree(config, "dst")
        entries = [p for p in dst.iterdir() if p.name != ".git"]
        assert entries == []


if __name__ == "__main__":
    pytest_bazel.main()

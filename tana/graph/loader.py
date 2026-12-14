from pathlib import Path

from pydantic import BaseModel, Field

from tana.domain.nodes import Node
from tana.graph.graph import TanaGraph


class WorkspaceExport(BaseModel):
    format_version: int | None = Field(1, alias="formatVersion")
    docs: list[Node]


def load_workspace(path: Path) -> TanaGraph:
    payload = WorkspaceExport.model_validate_json(path.read_bytes())
    return TanaGraph(payload.docs)

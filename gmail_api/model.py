"""Wire conventions shared by Gmail REST resources and request bodies."""

from typing import Any

from pydantic import BaseModel, ConfigDict
from pydantic.alias_generators import to_camel


class GmailModel(BaseModel):
    model_config = ConfigDict(alias_generator=to_camel, populate_by_name=True)

    def to_gmail(self) -> dict[str, Any]:
        """Use Gmail field names and omit None values, including on nested resources."""
        return self.model_dump(by_alias=True, exclude_none=True)

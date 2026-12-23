"""Static serving for a frontend that `//devinfra/js:vite_bundle.bzl` built."""

import hashlib
import os
from pathlib import Path

from starlette.datastructures import Headers
from starlette.responses import FileResponse, Response
from starlette.staticfiles import NotModifiedResponse, StaticFiles
from starlette.types import Scope


class ViteBundleFiles(StaticFiles):
    """Serves a `vite_bundle` directory so that browsers pick up a deploy on their next load.

    Files under `chunks/` have a content hash in their name and are cached for good. Browsers check
    the others on every load. Their ETag covers the content, because Starlette's covers mtime and
    size: Bazel normalizes mtimes, and `index.html` and `main.js` keep their size when only the
    chunk names in them change.
    """

    def file_response(
        self, full_path: str | os.PathLike[str], stat_result: os.stat_result, scope: Scope, status_code: int = 200
    ) -> Response:
        if self.get_path(scope).startswith("chunks/"):
            response = super().file_response(full_path, stat_result, scope, status_code)
            response.headers["Cache-Control"] = "public, max-age=31536000, immutable"
            return response
        digest = hashlib.sha256(Path(full_path).read_bytes()).hexdigest()
        response = FileResponse(
            full_path,
            status_code=status_code,
            headers={"Cache-Control": "no-cache", "ETag": f'"{digest}"'},
            stat_result=stat_result,
        )
        del response.headers["last-modified"]
        if self.is_not_modified(response.headers, Headers(scope=scope)):
            return NotModifiedResponse(response.headers)
        return response

# syntax=docker/dockerfile:1
# Use the tested Linux x64 release. No model, compiler or GPU is needed to build.
FROM nvidia/cuda:13.4.3-runtime-ubuntu24.04@sha256:f58bd7a0701fae3a2160f22e1d451b77b349bd9ef83dad76f5529aa413c149a8
COPY --from=ghcr.io/astral-sh/uv:0.13.15@sha256:9e1afff0fa28872489c48436636abdb8b81f1a7cb4ad2052e73cb28b834f0027 /uv /usr/local/bin/uv
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates python3 \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /opt/basalt
ADD --checksum=sha256:f398fc998b1d54136c400684607c6e0ee2bb2c4169f179c700976c7da0da85bd https://github.com/jesdga95/basalt/releases/download/v0.8.0/basalt-v0.8.0-linux-x64.tar.gz /tmp/basalt.tar.gz
RUN tar -xzf /tmp/basalt.tar.gz --strip-components=1 && rm /tmp/basalt.tar.gz \
    && UV_PYTHON_DOWNLOADS=never UV_NO_CACHE=1 uv sync --frozen --no-dev --python /usr/bin/python3

ENV HOME=/tmp PYTHONUNBUFFERED=1
USER 65532:65532
RUN bin/basalt serve --help >/dev/null
ENTRYPOINT ["/opt/basalt/bin/basalt", "serve"]

# syntax=docker/dockerfile:1
# Use the tested Linux x64 release. No model, compiler or GPU is needed to build.
FROM nvidia/cuda:13.4.3-runtime-ubuntu24.04@sha256:f58bd7a0701fae3a2160f22e1d451b77b349bd9ef83dad76f5529aa413c149a8
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates python3-venv \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /opt/basalt
ADD --checksum=sha256:800395a6520157e02096d9397548e8da0f492077e13b4c8fbc409659132852a3 https://github.com/jesdga95/basalt/releases/download/v0.7.3/basalt-v0.7.3-linux-x64.tar.gz /tmp/basalt.tar.gz
RUN tar -xzf /tmp/basalt.tar.gz --strip-components=1 && rm /tmp/basalt.tar.gz \
    && python3 -m venv .venv \
    && .venv/bin/pip install --no-cache-dir --only-binary=:all: -r requirements.txt

ENV HOME=/tmp PYTHONUNBUFFERED=1
USER 65532:65532
RUN bin/basalt serve --help >/dev/null
ENTRYPOINT ["/opt/basalt/bin/basalt", "serve"]

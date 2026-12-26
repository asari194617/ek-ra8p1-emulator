FROM ghcr.io/astral-sh/uv:0.14.0 AS uv
FROM python:3.13-slim-trixie
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg && rm -rf /var/lib/apt/lists/*
COPY --from=uv /uv /usr/local/bin/uv
WORKDIR /app
ENV UV_PYTHON_DOWNLOADS=never PYTHONUNBUFFERED=1
COPY pyproject.toml uv.lock README.md ./
COPY src/ src/
RUN uv sync --locked --no-dev
USER 65532:65532
EXPOSE 8781
ENTRYPOINT ["/app/.venv/bin/ek-ra8p1-emulator", "--host", "0.0.0.0"]

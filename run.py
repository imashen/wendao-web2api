from __future__ import annotations

import os

import uvicorn

from app import app


if __name__ == "__main__":
    host = os.getenv("WENDAO_HOST", "127.0.0.1").strip() or "127.0.0.1"
    try:
        port = int(os.getenv("WENDAO_PORT", "8787"))
    except ValueError:
        port = 8787
    uvicorn.run(
        app,
        host=host,
        port=port,
        log_level=os.getenv("WENDAO_LOG_LEVEL", "info"),
    )

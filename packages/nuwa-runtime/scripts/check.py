"""Check adapter syntax without importing optional runtime dependencies."""
from pathlib import Path

root = Path(__file__).resolve().parents[1]
for directory in (root / "scripts", root / "test", root / "src"):
    for path in directory.glob("*.py"):
        compile(path.read_bytes(), str(path), "exec")

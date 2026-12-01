"""Build a host-local, hash-pinned Python component, without upstream installers."""
import hashlib
import json
from pathlib import Path, PurePosixPath
import shutil
import subprocess
import tempfile
import tarfile

ROOT = Path(__file__).resolve().parents[1]


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build():
    source = json.loads((ROOT / "source.lock.json").read_text())
    archive = ROOT / source["archive"]
    if digest(archive) != source["sha256"]:
        raise RuntimeError("Nuwa source archive digest mismatch")
    dist = ROOT / "dist"
    dist.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="build-", dir=dist) as temporary:
        staging = Path(temporary)
        vendor = staging / "vendor"
        vendor.mkdir()
        with tarfile.open(archive, "r:gz") as package:
            members = package.getmembers()
            if len(members) != len(source["files"]):
                raise RuntimeError("Nuwa source inventory mismatch")
            seen = set()
            for member in members:
                name = PurePosixPath(member.name)
                if (not member.isfile() or name.is_absolute() or ".." in name.parts
                        or member.name not in source["files"] or member.name in seen
                        or member.size > 8 << 20):
                    raise RuntimeError("Unsafe Nuwa archive member")
                seen.add(member.name)
                data = package.extractfile(member).read()
                if hashlib.sha256(data).hexdigest() != source["files"][member.name]:
                    raise RuntimeError("Nuwa source member digest mismatch")
                target = vendor / member.name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
        subprocess.run(["uv", "venv", "--python", "3.12.13", str(staging / ".venv")], check=True)
        python = staging / ".venv" / ("Scripts/python.exe" if __import__("os").name == "nt" else "bin/python")
        subprocess.run(["uv", "pip", "sync", "--require-hashes", "--only-binary", ":all:", "--python", str(python), str(ROOT / "build-requirements.lock")], check=True)
        subprocess.run(["uv", "pip", "sync", "--require-hashes", "--only-binary", ":all:", "--no-binary", "jieba", "--no-build-isolation", "--python", str(python), str(ROOT / "requirements.lock")], check=True)
        for path in list((ROOT / "src").iterdir()):
            if path.is_file():
                shutil.copyfile(path, staging / path.name)
        for name in ("source.lock.json", "requirements.lock", "build-requirements.lock"):
            shutil.copyfile(ROOT / name, staging / name)
        installed = subprocess.check_output([str(python), "-I", "-c", "import importlib.metadata,json; print(json.dumps({d.metadata['Name']:d.version for d in importlib.metadata.distributions()}))"], text=True)
        files = {path.relative_to(staging).as_posix(): digest(path)
                 for path in staging.rglob("*") if path.is_file() and ".venv" not in path.parts}
        manifest = {"protocol": 1, "python_version": "3.12.13", "nuwa_version": source["version"],
                    "upstream_harness": source["upstream_harness"], "source_sha256": source["sha256"],
                    "dependencies_sha256": digest(ROOT / "requirements.lock"),
                    "dependencies": json.loads(installed), "files": files}
        (staging / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        output = dist / "local"
        if output.is_symlink():
            raise RuntimeError("Nuwa output cannot be a symlink")
        if output.exists():
            shutil.rmtree(output)
        shutil.move(str(staging), str(output))
    print("Managed Nuwa component built in packages/nuwa-runtime/dist/local")


if __name__ == "__main__":
    build()

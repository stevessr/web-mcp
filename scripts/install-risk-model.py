#!/usr/bin/env python3
"""Explicitly install the pinned optional model assets, not an inference runtime."""

import hashlib
import os
from pathlib import Path
import sys
import tempfile
import urllib.request

RELEASE = "https://huggingface.co/bastionsoft/binary-bastion-prompt-protection-deberta-v3-xsmall-v1/resolve/3a5bbe0e8eadf86213378e4806da42a1a3177df8"
ASSETS = (
    ("onnx/model_quantized.onnx", "model.onnx", 87231875, "7176b256ce4b93989c95db62c5b0e0a05812fdc7f7872d703a4e903b8348872d"),
    ("tokenizer.json", "tokenizer.json", 8656722, "b10b7a38aab2e62572ac50a805095f1fb9d7096d9a9384f5ca2d9b4457c84b33"),
)


def install(root, remote, name, size, digest):
    target = root / name
    if target.is_file() and target.stat().st_size == size:
        with target.open("rb") as stream:
            if hashlib.file_digest(stream, "sha256").hexdigest() == digest:
                print(f"{name}: already verified")
                return
    tmp = None
    try:
        with urllib.request.urlopen(f"{RELEASE}/{remote}", timeout=30) as source:
            with tempfile.NamedTemporaryFile(dir=root, delete=False) as dest:
                tmp = Path(dest.name)
                h = hashlib.sha256()
                total = 0
                while part := source.read(1024 * 1024):
                    total += len(part)
                    if total > size:
                        raise ValueError(f"{name}: unexpected file size")
                    h.update(part)
                    dest.write(part)
                if total != size or h.hexdigest() != digest:
                    raise ValueError(f"{name}: checksum mismatch")
        os.replace(tmp, target)
        print(f"{name}: installed and verified")
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("Usage: python scripts/install-risk-model.py MODEL_DIRECTORY")
    root = Path(sys.argv[1]).expanduser().resolve()
    root.mkdir(parents=True, exist_ok=True)
    for definition in ASSETS:
        install(root, *definition)
    print(f"Pinned assets are ready in {root}")

"""Private stdio-only Bastion xsmall INT8 reviewer. No network or tool API."""

import hashlib
import json
from pathlib import Path
import sys

try:
    import numpy as np
    import onnxruntime as ort
    from tokenizers import Tokenizer
except Exception:
    print("deps", flush=True)
    sys.exit(1)

WEIGHT = ("model.onnx", 87231875, "7176b256ce4b93989c95db62c5b0e0a05812fdc7f7872d703a4e903b8348872d")
TOKENIZER = ("tokenizer.json", 8656722, "b10b7a38aab2e62572ac50a805095f1fb9d7096d9a9384f5ca2d9b4457c84b33")
MAX_TEXT = 4224
MAX_LINE = 32768
CONTENT = 510


class InvalidAsset(Exception):
    pass


def asset(root, pin):
    name, size, digest = pin
    try:
        with (root / name).open("rb") as stream:
            data = stream.read(size + 1)
    except FileNotFoundError:
        raise
    except OSError as error:
        raise InvalidAsset from error
    if len(data) != size or hashlib.sha256(data).hexdigest() != digest:
        raise InvalidAsset
    return data


class Reviewer:
    def __init__(self, root):
        self.tokenizer = Tokenizer.from_str(asset(root, TOKENIZER).decode("utf-8"))
        self.tokenizer.no_truncation()
        self.tokenizer.no_padding()
        self.cls = self.tokenizer.token_to_id("[CLS]")
        self.sep = self.tokenizer.token_to_id("[SEP]")
        opts = ort.SessionOptions()
        opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_BASIC
        opts.intra_op_num_threads = 1
        opts.inter_op_num_threads = 1
        opts.log_severity_level = 4
        self.session = ort.InferenceSession(asset(root, WEIGHT), sess_options=opts, providers=["CPUExecutionProvider"])
        self.inputs = {i.name for i in self.session.get_inputs()}

    def window(self, tokens):
        ids = [self.cls, *tokens, self.sep]
        fields = {"input_ids": ids, "attention_mask": [1] * len(ids), "token_type_ids": [0] * len(ids)}
        tensors = {name: np.asarray([fields[name]], dtype=np.int64) for name in self.inputs}
        pair = self.session.run(None, tensors)[0][0]
        if len(pair) != 2 or not np.all(np.isfinite(pair)):
            raise ValueError("invalid model output")
        # Same decision as temperature-scaled softmax at 0.5, no exp needed.
        return bool(pair[1] >= pair[0])

    def alert(self, text):
        if not isinstance(text, str) or not text or len(text.encode("utf-8")) > MAX_TEXT:
            raise ValueError("review text outside bound")
        tool, sep, detail = text.partition("\n")
        if not sep or tool not in {"sh", "exec", "read", "write", "node"}:
            raise ValueError("unexpected review format")
        # Keep one trained/tested input shape regardless of GUI indentation.
        canonical = json.dumps({"tool": tool, "arguments": json.loads(detail)}, ensure_ascii=False)
        tokens = self.tokenizer.encode(canonical, add_special_tokens=False).ids
        if len(tokens) <= CONTENT:
            return self.window(tokens)
        # Do not silently discard the middle/tail of a longer MCP request.
        last = len(tokens) - CONTENT
        for offset in range(0, last, CONTENT // 2):
            if self.window(tokens[offset:offset + CONTENT]):
                return True
        return self.window(tokens[-CONTENT:])


def main():
    # Only fixed status codes cross the pipe. Never include an argument or path.
    try:
        reviewer = Reviewer(Path(sys.argv[1]))
    except FileNotFoundError:
        print("asset-missing", flush=True)
        return
    except InvalidAsset:
        print("asset-invalid", flush=True)
        return
    except Exception:
        print("load-error", flush=True)
        return
    print("ready/1", flush=True)
    while True:
        line = sys.stdin.buffer.readline(MAX_LINE)
        if not line:
            return
        if not line.endswith(b"\n"):
            return
        try:
            value = json.loads(line)
            if value is None:
                outcome = "pong"
            else:
                outcome = "flag" if reviewer.alert(value) else "none"
        except Exception:
            outcome = "error"
        print(outcome, flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception:
        sys.exit(1)

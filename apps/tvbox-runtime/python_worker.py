"""Single invocation of a locally reviewed Spider inside the runtime service."""

import importlib.util
import inspect
import json
import os
from pathlib import Path
import sys


def dispatch(request):
    value = request.get("value", "")
    page = str(request.get("page") or 1)
    methods = {
        "home": ("homeContent", (True,)),
        "homeVod": ("homeVideoContent", ()),
        "category": ("categoryContent", (value, page, True, request.get("filters") or {})),
        "search": ("searchContent", (value, False, page)),
        "detail": ("detailContent", ([value],)),
        "play": ("playerContent", (request.get("flag", ""), value, [])),
        "action": ("action", (value,)),
    }
    method, args = methods[request["op"]]
    if len(sys.argv) != 2:
        raise ValueError()
    path = Path(sys.argv[1])
    if not path.is_absolute() or str(path).startswith(("\\\\", "//")) or path.suffix.lower() != ".py":
        raise ValueError()
    # Support local packages such as base.spider beside the approved module.
    sys.path.insert(0, str(path.parent))
    spec = importlib.util.spec_from_file_location("tvbox_entry", path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    spider = module.Spider()
    init = getattr(spider, "init", None)
    if init:
        invoke(init, (request.get("ext") or "", request.get("siteKey") or ""), 0)
    return invoke(getattr(spider, method), args, 2 if method == "searchContent" else len(args))


def invoke(fn, args, minimum):
    # Match a shorter init/search signature before calling. A TypeError from
    # inside the plugin must never cause a second invocation.
    signature = inspect.signature(fn)
    for length in range(len(args), minimum - 1, -1):
        try:
            signature.bind(*args[:length])
        except TypeError:
            continue
        return fn(*args[:length])
    raise TypeError()


def main():
    # Reserve a separate descriptor for the reply; plugin prints, logger
    # diagnostics and startup messages from local dependencies aren't protocol.
    with os.fdopen(os.dup(1), "wb") as reply, open(os.devnull, "wb") as sink:
        os.dup2(sink.fileno(), 1)
        os.dup2(sink.fileno(), 2)
        raw = sys.stdin.buffer.read((1 << 20) + 1)
        if len(raw) > 1 << 20:
            raise ValueError()
        request = json.loads(raw)
        result = dispatch(request)
        if isinstance(result, str):
            if request["op"] == "play" and result.startswith("https://"):
                result = {"url": result}
            elif request["op"] != "action" or result.strip().startswith(("{", "[")):
                result = json.loads(result)
        if not isinstance(result, (dict, list)) and not (request["op"] == "action" and isinstance(result, str)):
            raise ValueError()
        reply.write(json.dumps(result, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8"))


if __name__ == "__main__":
    try:
        main()
    except BaseException:
        sys.exit(1)

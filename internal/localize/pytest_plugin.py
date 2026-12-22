"""Records, for each test pytest runs, whether it failed and which project
functions it called. Standard library only, so it needs nothing installed
in the project's environment. See pytest.go."""
import json
import os
import sys
import threading

_ROOT = os.path.realpath(os.environ["JANETCODE_SPECTRA_ROOT"]) + os.sep
_MAX = int(os.environ["JANETCODE_SPECTRA_MAX"])
_FIRST = set(json.loads(os.environ["JANETCODE_SPECTRA_FIRST"]))
_called = set()
_known = {}
_results = {}


def _profile(frame, event, arg):
    if event == "call":
        _called.add(frame.f_code)


def _describe(code):
    """[path, name, first line, last line], or None for code that is not
    a named function of the project outside its tests."""
    if not os.path.isabs(code.co_filename):
        return None  # generated code: "<string>", "<frozen os>"
    path = os.path.realpath(code.co_filename)
    name = getattr(code, "co_qualname", code.co_name).replace("<locals>.", "")
    base = os.path.basename(path)
    if not path.startswith(_ROOT) or "<" in name or base == "conftest.py":
        return None
    if base.startswith("test_") or base.endswith("_test.py"):
        return None
    lines = [n for _, _, n in code.co_lines() if n] if hasattr(code, "co_lines") else []
    first = code.co_firstlineno
    return [path[len(_ROOT):].replace(os.sep, "/"), name, first, max(lines, default=first)]


def pytest_collection_modifyitems(config, items):
    items.sort(key=lambda i: i.nodeid not in _FIRST)
    del items[_MAX:]


def pytest_runtest_setup(item):
    _called.clear()
    threading.setprofile(_profile)
    sys.setprofile(_profile)


def pytest_runtest_logreport(report):
    r = _results.setdefault(report.nodeid, {"failed": False, "funcs": []})
    r["failed"] = r["failed"] or report.failed
    if report.when != "teardown":
        return
    sys.setprofile(None)
    threading.setprofile(None)
    for code in list(_called):
        if code not in _known:
            _known[code] = _describe(code)
        if _known[code] and _known[code] not in r["funcs"]:
            r["funcs"].append(_known[code])
    # Written after every test, so a run cut short keeps what it has.
    tmp = os.environ["JANETCODE_SPECTRA_OUT"] + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(_results, f)
    os.replace(tmp, os.environ["JANETCODE_SPECTRA_OUT"])

import json
import sys
from importlib import import_module
from types import ModuleType, SimpleNamespace
from unittest.mock import patch


LOCKFILE_PLUGIN = "build/plugins/lib/nots/package_manager/lockfile.py"
REGISTRY = "https://npm.yandex-team.ru"


def lockfile_api(root):
    # The reader gets JSON lockfiles and the fixture's registry. Older readers
    # load the registry from the Tier 0 YAML policy at import time.
    package = ModuleType("_nots_lockfile_reference")
    package.__path__ = [str((root / LOCKFILE_PLUGIN).parent)]
    yaml = ModuleType("ymakeyaml")
    yaml.CSafeLoader = None
    yaml.load = lambda stream, **_: json.loads(stream.read().strip() or b"null")
    config = SimpleNamespace(load_tier0_settings=lambda: {"pnpm": {"defaults": {"registry": REGISTRY}}})
    modules = {package.__name__: package, yaml.__name__: yaml, f"{package.__name__}.common_config": config}
    with patch.dict(sys.modules, modules), patch.object(sys, "dont_write_bytecode", True):
        return import_module(f"{package.__name__}.lockfile").Lockfile


def accepts_v6(root, path):
    reader = lockfile_api(root)
    try:
        lockfile = reader.load(str(path))
    except Exception as error:
        if "lockfileVersion" in str(error):
            return False
        raise
    version = lockfile.data["lockfileVersion"]
    if version != "9.0":
        raise AssertionError(f"Upstream reader normalized the v6 lockfile to {version!r}, expected '9.0'")
    return True

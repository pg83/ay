"""Rust build support for trees that predate Rust modules.

Arcadia d02375f8 predates Rust modules. The files below are trunk's Rust
module and macro definitions (2026-11) and the Rust support of Arcadia
3b36097f: the ymake plugin, the toolchain and the
shared runtime, and the two ymake.core.conf lines that enable them. A tree
with its own build/conf/rust.conf keeps it. The compatibility fixture also
enables direct PY3 peers of Rust crates, as trunk's python.conf does.

Trunk's rust.conf restricts Rust modules to contrib/, build/rust/,
build/tests/rust/ and a few listed directories, so the fixtures live in
build/tests/rust/.
"""

from tst.make.lib import PROJECT as _PROJECT

PROJECT = "build/tests/rust/" + _PROJECT

RUST_CONF = r'''# Rust libraries are compiled as whole crates. Each crate exports Rust
# metadata and a separate native archive.

_RUST_ROOT=src/lib.rs
_RUST_SOURCES=
_RUST_INPUTS=
_RUST_BUILD_SCRIPT=
_RUST_BUILD_SCRIPT_TOOL=
_RUST_BUILD_SCRIPT_FLAG=
_RUST_PROC_MACROS=
_RUST_PROC_TOOLS=
_RUST_METADATA_OUTPUT=
_RUST_METADATA_OUTPUT_FLAG=
_RUST_BUILD_INFO_OUTPUT=
_RUST_BUILD_INFO_OUTPUT_FLAG=
_RUST_FEATURES=
_RUST_FLAGS=
_RUST_ENV=
_RUST_BUILD_TOOLS=
_RUST_BUILD_TOOL_ENV=
_RUST_ALIASES=
_RUST_VERSION=0.0.0
_RUST_EDITION=2021
_RUST_MANIFEST=
_RUST_MANIFEST_FLAG=
_RUST_MANIFEST_DIR=$CURDIR
_RUST_KIND=rlib
_RUST_MODE=target
_RUST_SANITIZER=
when ($SANITIZER_TYPE == "memory" || $SANITIZER_TYPE == "address" || $SANITIZER_TYPE == "thread" || $SANITIZER_TYPE == "leak") {
    _RUST_SANITIZER=$SANITIZER_TYPE
}

# Rust host binaries use the GNU distributions packaged in build/platform/rust,
# independently of ya's musl host C++ toolchain and the selected target platform.
_RUST_HOST_TARGET=unsupported
when ($HOST_OS_LINUX && $HOST_ARCH_X86_64) {
    _RUST_HOST_TARGET=x86_64-unknown-linux-gnu
}
elsewhen ($HOST_OS_LINUX && $HOST_ARCH_ARM64) {
    _RUST_HOST_TARGET=aarch64-unknown-linux-gnu
}
elsewhen ($HOST_OS_DARWIN && $HOST_ARCH_ARM64) {
    _RUST_HOST_TARGET=aarch64-apple-darwin
}
elsewhen ($HOST_OS_DARWIN && $HOST_ARCH_X86_64) {
    _RUST_HOST_TARGET=x86_64-apple-darwin
}
elsewhen ($HOST_OS_WINDOWS && $HOST_ARCH_X86_64) {
    _RUST_HOST_TARGET=x86_64-pc-windows-msvc
}

_RUST_TARGET=unsupported
when ($_RUST_MODE == "host") {
    _RUST_TARGET=$_RUST_HOST_TARGET
}
elsewhen ($OS_LINUX && $ARCH_X86_64) {
    _RUST_TARGET=x86_64-unknown-linux-gnu
    when ($MUSL == "yes") {
        _RUST_TARGET=x86_64-unknown-linux-musl
    }
}
elsewhen ($OS_LINUX && $ARCH_AARCH64) {
    _RUST_TARGET=aarch64-unknown-linux-gnu
    when ($MUSL == "yes") {
        _RUST_TARGET=aarch64-unknown-linux-musl
    }
}
elsewhen ($OS_DARWIN && $ARCH_ARM64) {
    _RUST_TARGET=aarch64-apple-darwin
}
elsewhen ($OS_DARWIN && $ARCH_X86_64) {
    _RUST_TARGET=x86_64-apple-darwin
}
elsewhen ($OS_WINDOWS && $ARCH_X86_64) {
    _RUST_TARGET=x86_64-pc-windows-msvc
}

_RUST_OPT_LEVEL=0
_RUST_DEBUGINFO=2
when ($BUILD_TYPE == "RELEASE" || $BUILD_TYPE == "MINSIZEREL") {
    _RUST_OPT_LEVEL=3
    _RUST_DEBUGINFO=0
}
elsewhen ($BUILD_TYPE == "RELWITHDEBINFO") {
    _RUST_OPT_LEVEL=3
}

_RUST_COMMAND=$YMAKE_PYTHON3 ${input:"build/scripts/rust.py"} compile \
    --rust-root $RUST_RESOURCE_GLOBAL --clang-root $CLANG20_RESOURCE_GLOBAL \
    --source-root $ARCADIA_ROOT --build-root $ARCADIA_BUILD_ROOT \
    --manifest-dir $_RUST_MANIFEST_DIR --kind $_RUST_KIND --mode $_RUST_MODE \
    --target $_RUST_TARGET --name $REALPRJNAME --version $_RUST_VERSION \
    --edition $_RUST_EDITION --opt-level $_RUST_OPT_LEVEL --debuginfo $_RUST_DEBUGINFO \
    --sanitizer=$_RUST_SANITIZER \
    --crate-root ${input=TEXT:_RUST_ROOT} --output $TARGET \
    $_RUST_METADATA_OUTPUT_FLAG ${noauto;output:_RUST_METADATA_OUTPUT} \
    $_RUST_BUILD_INFO_OUTPUT_FLAG ${noauto;output:_RUST_BUILD_INFO_OUTPUT} \
    $_RUST_MANIFEST_FLAG ${input=TEXT:_RUST_MANIFEST} \
    $_RUST_BUILD_SCRIPT_FLAG $_RUST_BUILD_SCRIPT_TOOL \
    --features $_RUST_FEATURES ${pre=--flag=;quo:_RUST_FLAGS} --env $_RUST_ENV $_RUST_BUILD_TOOL_ENV \
    --aliases $_RUST_ALIASES --proc-macros $_RUST_PROC_TOOLS \
    --direct ${tags_in=local,RUST|local,RUST_HOST:PEERS} \
    --dependencies ${tags_in=RUST|RUST_HOST:PEERS} $_RUST_PROC_TOOLS \
    --native ${tags_out=RUST|RUST_HOST|RUST_RUNTIME|RUST_PROC_MACRO|RESOURCE_LIB:PEERS} \
    ${hide;input=TEXT:_RUST_SOURCES} ${hide;input=TEXT:_RUST_INPUTS} \
    ${hide;kv:"p RS"} ${hide;kv:"pc light-red"} ${hide;kv:"show_out"}

macro CRATE_ROOT(Path) {
    SET(_RUST_ROOT $Path)
}

macro CRATE_SOURCES(Files...) {
    SET_APPEND(_RUST_SOURCES $Files)
}

macro CRATE_INPUTS(Files...) {
    SET_APPEND(_RUST_INPUTS $Files)
}

macro CRATE_VERSION(Version) {
    SET(_RUST_VERSION $Version)
}

macro CRATE_EDITION(Edition) {
    SET(_RUST_EDITION $Edition)
}

macro CRATE_MANIFEST(Path) {
    SET(_RUST_MANIFEST $Path)
    SET(_RUST_MANIFEST_FLAG --manifest)
}

macro CRATE_MANIFEST_DIR(Dir) {
    SET(_RUST_MANIFEST_DIR ${CURDIR}/$Dir)
}

macro CRATE_FEATURES(Features...) {
    SET_APPEND(_RUST_FEATURES $Features)
}

macro CRATE_FLAGS(Flags...) {
    SET_APPEND(_RUST_FLAGS $Flags)
}

macro CRATE_ENV(Values...) {
    SET_APPEND(_RUST_ENV $Values)
}

### Expose a host tool to build.rs through an environment variable.
macro CRATE_BUILD_TOOL(Name, Dir) {
    SET_APPEND(_RUST_BUILD_TOOLS $Name=$Dir)
}

### Map the Rust dependency name used in source code to its PEERDIR.
macro CRATE_DEPENDENCY_ALIAS(Name, Dir) {
    SET_APPEND(_RUST_ALIASES $Name=$Dir)
}

### List all procedural macros needed by this crate's dependency closure.
macro CRATE_PROC_MACROS(Dirs...) {
    SET_APPEND(_RUST_PROC_MACROS $Dirs)
}

macro CRATE_BUILD_SCRIPT(Dir) {
    SET(_RUST_BUILD_SCRIPT $Dir)
}

macro CRATE_BUILD_DEPS(Dirs...) {
    PEERDIR($Dirs)
}

macro _RUST_EPILOGUE() {
    _RUST_CONFIGURE()
}

module _RUST_BASE: _BARE_UNIT {
    RESTRICT_PATH(contrib/ build/rust/ build/tests/rust/ taxi/tars/tars_search/rust quality/relev_tools/bert_models/lib/hf_tokenizer/rust MSG Rust modules are restricted to contrib/ and the listed exceptions)

    .CMD=$_RUST_COMMAND
    .EXTS=.a .lib .rlib .tar .sbom
    .NODE_TYPE=Bundle
    .PEERDIR_POLICY=as_build_from
    .PROXY=yes
    .DEFAULT_NAME_GENERATOR=DirName
    .ALIASES=SRCS=CRATE_SOURCES

    MODULE_PREFIX=lib
    MODULE_SUFFIX=.a
    when ($OS_WINDOWS) {
        MODULE_SUFFIX=.lib
    }
    SET(MODULE_TYPE LIBRARY)
    SET(MODULE_LANG RUST)
    SET(MODULE_TAG RUST)
    SET(PEERDIR_TAGS RUST RUST_RUNTIME RUST_PROC_MACRO __EMPTY__ RESOURCE_LIB)
    SET(NEED_PLATFORM_PEERDIRS no)
    PEERDIR(build/platform/rust build/platform/clang)
}

module _RUST_LIBRARY: _RUST_BASE {
    PEERDIR(build/rust/staticlib)
}

module _RUST_HOST_LIBRARY: _RUST_BASE {
    SET(MODULE_TAG RUST_HOST)
    SET(PEERDIR_TAGS RUST_HOST RUST_PROC_MACRO __EMPTY__ RESOURCE_LIB)
    SET(_RUST_MODE host)
    SET(START_TARGET no)
    MODULE_SUFFIX=-host.a
    when ($HOST_OS_WINDOWS) {
        MODULE_SUFFIX=-host.lib
    }
}

### A build script is a host program in its own directory. PEERDIR selects
### host Rust libraries, even when ya's host C++ toolchain targets musl.
module RUST_BUILD_SCRIPT: _RUST_BASE {
    .EPILOGUE=_RUST_EPILOGUE
    .NODE_TYPE=Program
    .FINAL_TARGET=yes
    SET(MODULE_TAG RUST_BUILD_SCRIPT)
    SET(MODULE_TYPE PROGRAM)
    SET(PEERDIR_TAGS RUST_HOST RUST_PROC_MACRO __EMPTY__ RESOURCE_LIB)
    SET(_RUST_KIND bin)
    SET(_RUST_MODE host)
    MODULE_PREFIX=
    MODULE_SUFFIX=
    when ($HOST_OS_WINDOWS) {
        MODULE_SUFFIX=.exe
    }
}

### Compile a crate for the target. Host variants are selected internally by
### proc-macro and build-script dependencies; they share the same source files.
multimodule CRATE {
    module RUST: _RUST_LIBRARY {
        .EPILOGUE=_RUST_EPILOGUE
    }
    module RUST_HOST: _RUST_HOST_LIBRARY {
        .EPILOGUE=_RUST_EPILOGUE
    }
}

### A procedural macro is a tool loaded into the host Rust compiler.
module CRATE_PROC_MACRO: _RUST_BASE {
    .EPILOGUE=_RUST_EPILOGUE
    .NODE_TYPE=Program
    .FINAL_TARGET=yes
    SET(MODULE_TAG RUST_PROC_MACRO)
    SET(MODULE_TYPE PROGRAM)
    SET(PEERDIR_TAGS RUST_HOST __EMPTY__ RESOURCE_LIB)
    SET(_RUST_KIND proc-macro)
    SET(_RUST_MODE host)
    MODULE_SUFFIX=.so
    when ($HOST_OS_DARWIN) {
        MODULE_SUFFIX=.dylib
    }
    elsewhen ($HOST_OS_WINDOWS) {
        MODULE_PREFIX=
        MODULE_SUFFIX=.dll
    }
}

### The shared target runtime has no dependencies on application crates.
module RUST_RUNTIME: _RUST_BASE {
    .EPILOGUE=_RUST_EPILOGUE
    .NODE_TYPE=Library
    .FINAL_TARGET=yes
    SET(MODULE_TAG RUST_RUNTIME)
    SET(PASS_PEERS no)
    SET(_RUST_KIND runtime)
}
'''

RUST_PLUGIN = r'''"""Configure whole-crate Rust compilation and host build-script tools."""

import ymake


def values(unit, name):
    return [value for value in (unit.get(name) or "").split() if value != "$" + name]


@ymake.macro
def _RUST_CONFIGURE(unit: ymake.Unit):
    mode = unit.get("_RUST_MODE")
    if unit.get("_RUST_KIND") == "rlib" and mode == "target" and unit.get("SANITIZER_TYPE") == "memory":
        unit.onpeerdir(["contrib/restricted/rust_msan"])
    if unit.get("_RUST_KIND") == "rlib":
        suffix = "-host.rlib" if mode == "host" else ".rlib"
        unit.set(["_RUST_METADATA_OUTPUT", "${BINDIR}/${MODULE_PREFIX}${REALPRJNAME}" + suffix])
        unit.set(["_RUST_METADATA_OUTPUT_FLAG", "--metadata-output"])
        unit.set(["_RUST_BUILD_INFO_OUTPUT", "${BINDIR}/${MODULE_PREFIX}${REALPRJNAME}" + suffix[:-5] + ".build.tar"])
        unit.set(["_RUST_BUILD_INFO_OUTPUT_FLAG", "--build-info-output"])

    script = unit.get("_RUST_BUILD_SCRIPT")
    if script:
        unit.set(["_RUST_BUILD_SCRIPT_TOOL", '${tool:"' + script + '"}'])
        unit.set(["_RUST_BUILD_SCRIPT_FLAG", "--build-script-program"])

    macros = values(unit, "_RUST_PROC_MACROS")
    unit.set(["_RUST_PROC_TOOLS", " ".join('${tool:"' + path + '"}' for path in macros)])

    tools = []
    for value in values(unit, "_RUST_BUILD_TOOLS"):
        name, path = value.split("=", 1)
        tools.append(name + '=${tool:"' + path + '"}')
    unit.set(["_RUST_BUILD_TOOL_ENV", " ".join(tools)])
'''

RUST_PLATFORM = r'''RESOURCES_LIBRARY()

SUBSCRIBER(g:devtools-contrib)

DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON(RUST resources.json)

END()
'''

RUST_RESOURCES = r'''{
    "by_platform": {
        "darwin-arm64": {
            "uri": "sbr:14121998947"
        },
        "darwin-x86_64": {
            "uri": "sbr:14121997147"
        },
        "linux-aarch64": {
            "uri": "sbr:14121996555"
        },
        "linux-x86_64": {
            "uri": "sbr:14121996114"
        },
        "win32-x86_64": {
            "uri": "sbr:14122000721"
        }
    }
}
'''

RUST_RUNTIME = r'''RUST_RUNTIME(arcadia_rust_runtime)

CRATE_ROOT(lib.rs)

END()
'''

RUST_RUNTIME_ROOT = r'''// Fixed standard library, system allocator and abort-on-panic runtime.
// Application crates are linked separately through their native archives.

// Target libraries such as syn/proc-macro2 also reference standard-library
// monomorphizations exported by proc_macro, even outside the compiler process.
extern crate proc_macro;
'''

# The compile script runs only at build time; graphs reference its path.
RUST_SCRIPT = "# Rust compile driver; graph tests reference only its path.\n"


def install(test):
    if (test.root / "build/conf/rust.conf").is_file():
        return
    core = (test.root / "build/ymake.core.conf").read_text()
    for anchor, replacement in (
        # C++ modules link crates through PEERDIR.
        ("RESOURCE_LIB DLL_LIB\n", "RESOURCE_LIB DLL_LIB RUST\n"),
        ('@import "${CONF_ROOT}/conf/go.conf"\n',
         '@import "${CONF_ROOT}/conf/go.conf"\n@import "${CONF_ROOT}/conf/rust.conf"\n'),
    ):
        test.assertEqual(core.count(anchor), 1, anchor)
        core = core.replace(anchor, replacement)
    python = (test.root / "build/conf/python.conf").read_text()
    anchor = " RESOURCE_LIB DLL_LIB ALICE_NLG_LIB)"
    test.assertEqual(python.count(anchor), 1, anchor)
    python = python.replace(anchor, " RESOURCE_LIB DLL_LIB ALICE_NLG_LIB RUST)")
    for path, text in (
        ("build/ymake.core.conf", core),
        ("build/conf/python.conf", python),
        ("build/conf/rust.conf", RUST_CONF),
        ("build/plugins/rust.py", RUST_PLUGIN),
        ("build/scripts/rust.py", RUST_SCRIPT),
        ("build/platform/rust/ya.make", RUST_PLATFORM),
        ("build/platform/rust/resources.json", RUST_RESOURCES),
        ("build/rust/staticlib/ya.make", RUST_RUNTIME),
        ("build/rust/staticlib/lib.rs", RUST_RUNTIME_ROOT),
    ):
        test.write_tree(path, text)

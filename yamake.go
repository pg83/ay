package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var (
	parseBufPool         = sync.Pool{New: func() any { return new([]byte) }}
	parserPool           = sync.Pool{New: func() any { return &Parser{lex: &Lexer{}} }}
	astArgs              = newBumpAllocator[ANY]()
	astStmts             = newBumpAllocator[Stmt]()
	astFiles             = newBumpAllocator[MakeFile]()
	astUnknowns          = newBumpAllocator[UnknownStmt]()
	astModules           = newBumpAllocator[ModuleStmt]()
	astSrcs              = newBumpAllocator[SrcsStmt]()
	astPeerdirs          = newBumpAllocator[PeerdirStmt]()
	astIfs               = newBumpAllocator[IfStmt]()
	astSets              = newBumpAllocator[SetStmt]()
	astCFlags            = newBumpAllocator[CFlagsStmt]()
	astCXXFlags          = newBumpAllocator[CXXFlagsStmt]()
	astEnumSers          = newBumpAllocator[GenerateEnumSerializationStmt]()
	astConds             = newBumpAllocator[CondNode]()
	astEnds              = newBumpAllocator[EndStmt]()
	condFalse            = []CondNode{{Kind: ckString, Name: "no"}}
	strStructCodegenTool = internStr(structCodegenTool)
	includeStmtCount     uint32
)

var runAntlrKeywords = strKeySet(
	"IN",
	"IN_NOPARSE",
	"IN_DEPS",
	"OUT",
	"OUT_NOAUTO",
	"CWD",
	"OUTPUT_INCLUDES",
	"INDUCED_DEPS",
	"TOOL",
	"ENV",
	"STDOUT",
	"STDOUT_NOAUTO",
	"GRAMMAR_FILES",
	"GRAMMAR_CWD",
)

var runProgramKeywords = strKeySet(
	"IN",
	"IN_NOPARSE",
	"OUT",
	"OUT_NOAUTO",
	"STDOUT",
	"STDOUT_NOAUTO",
	"CWD",
	"ENV",
	"OUTPUT_INCLUDES",
	"INDUCED_DEPS",
	"IN_DEPS",
	"TOOL",
)

var structCodegenOutputIncludes = anysOf(
	"util/generic/singleton.h",
	"util/generic/strbuf.h",
	"util/generic/vector.h",
	"util/generic/ptr.h",
	"util/generic/yexception.h",
	"kernel/struct_codegen/reflection/reflection.h",
	"kernel/struct_codegen/reflection/floats.h",
)

var includeStatePool = sync.Pool{New: func() any {
	return &IncludeState{once: newIntSet(16)}
}}

var wordBytes = func() [256]uint8 {
	var table [256]uint8

	for i := range table {
		b := byte(i)

		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b >= 0x80:
			table[i] = 1
		}
	}

	for _, b := range []byte("_-./+:=*?$%~,!{}#[]@\\") {
		table[b] = 1
	}

	for _, b := range []byte(";&`^|<>\"'") {
		table[b] = 2
	}

	return table
}()

var stmtKindNames = [...][]string{
	stmtKindProgram:                   {"PROGRAM", "LIBRARY", "CUDA_DEVICE_LINK_LIBRARY", "DOCS", "DOCS_LIBRARY", "CRATE", "CRATE_PROC_MACRO", "RUST_BUILD_SCRIPT", "RUST_RUNTIME", "TS_PACKAGE", "TS_LIBRARY", "TS_TEST_FOR", "TS_PROGRAM", "TS_LIBRARY_FOR", "PY23_NATIVE_LIBRARY", "PY3_LIBRARY", "PY23_LIBRARY", "PY2_LIBRARY", "SANDBOX_TASK", "SANDBOX_PY3_TASK", "SANDBOX_PY23_TASK", "SANDBOX_PY23_3_TASK", "PY3_PROGRAM_BIN", "PY2_PROGRAM", "PY3_PROGRAM", "PY3TEST", "PY3TEST_BIN", "PY2TEST", "PY23_TEST", "PY2MODULE", "PY3MODULE", "PY_ANY_MODULE", "YQL_PREBUILT_TOOL", "YQL_UDF", "YQL_PYTHON_UDF", "YQL_PYTHON3_UDF", "PREBUILT_YQL_PYTHON_UDF", "PREBUILT_YQL_PYTHON3_UDF", "YQL_UDF_YDB", "YQL_UDF_CONTRIB", "YQL_UDF_TEST", "YQL_UDF_MINITEST", "YQL_LIBRARY", "YQL_PREBUILT_PROGRAM", "YQL_INTERNALIZED_LIBRARY", "YQL_INTERNALIZED_LIBRARY_FAT", "AI_PRESETS", "AI_ARTIFACTS", "AI_SKILL", "PROTO_LIBRARY", "ROS_LIBRARY", "MLAUNCH_LIBRARY", "MLAUNCH_COMPONENT", "MLAUNCH_PIPELINE", "SDC_DIAGS_LIBRARY", "GOLAUNCH_PROGRAM", "GOLAUNCH_COMPOSITE", "PROTO_DESCRIPTIONS", "PROTO_REGISTRY", "DLL", "DLL_TOOL", "SO_PROGRAM", "DYNAMIC_LIBRARY", "UDF_BASE", "PACKAGE", "UNION", "SDC_UNION", "CI_GROUP", "RESOURCES_LIBRARY", "GEN_LIBRARY", "PREBUILT_PROGRAM", "NOTS_BUNDLE_RUNNER", "FBS_LIBRARY", "GO_LIBRARY", "GO_PROGRAM", "GO_TEST", "GO_DLL", "EXECTEST", "UNITTEST_FOR", "UNITTEST", "UNITTEST_WITH_CUSTOM_ENTRY_POINT", "YT_UNITTEST", "GTEST", "G_BENCHMARK", "Y_BENCHMARK", "FUZZ", "BOOSTTEST", "BOOSTTEST_WITH_MAIN", "JAVA_LIBRARY", "JAVA_LIBRARY_SPLIT", "JAVA_LIBRARY_NON_SPLIT", "JAVA_PROGRAM", "JAVA_CONTRIB", "JAVA_CONTRIB_PROXY", "JAVA_CONTRIB_PROGRAM", "JAVA_CONTRIB_ANNOTATION_PROCESSOR", "JAVA_ANNOTATION_PROCESSOR", "JAVA_TEST_LIBRARY", "JUNIT5", "JUNIT6", "JTEST", "JTEST_FOR", "EXTERNAL_JAVA_LIBRARY", "JAR_LIBRARY", "DLL_JAVA"},
	stmtKindProtoSchema:               {"PROTO_SCHEMA"},
	stmtKindDeclareExternalResource:   {"DECLARE_EXTERNAL_RESOURCE", "DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE", "DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON", "DECLARE_EXTERNAL_RESOURCE_BY_JSON", "DECLARE_EXTERNAL_HOST_RESOURCES_PACK"},
	stmtKindPeerdir:                   {"PEERDIR"},
	stmtKindSrcs:                      {"SRCS"},
	stmtKindSet:                       {"SET"},
	stmtKindEnd:                       {"END"},
	stmtKindJoinSrcs:                  {"JOIN_SRCS"},
	stmtKindAddincl:                   {"ADDINCL"},
	stmtKindCflags:                    {"CFLAGS", "GLOBAL_CFLAGS"},
	stmtKindCxxflags:                  {"CXXFLAGS"},
	stmtKindConlyflags:                {"CONLYFLAGS"},
	stmtKindLdflags:                   {"LDFLAGS"},
	stmtKindSrcdir:                    {"SRCDIR"},
	stmtKindGlobalSrcs:                {"GLOBAL_SRCS"},
	stmtKindGenerateEnumSerialization: {"GENERATE_ENUM_SERIALIZATION"},
	stmtKindAliceGenerateNoexceptEnumSerialization: {"ALICE_GENERATE_NOEXCEPT_ENUM_SERIALIZATION"},
	stmtKindGenerateEnumSerializationWithHeader:    {"GENERATE_ENUM_SERIALIZATION_WITH_HEADER"},
	stmtKindDefault:                  {"DEFAULT"},
	stmtKindConfigureFile:            {"CONFIGURE_FILE"},
	stmtKindCreateBuildinfoFor:       {"CREATE_BUILDINFO_FOR"},
	stmtKindRunAntlr4Cpp:             {"RUN_ANTLR4_CPP"},
	stmtKindRunAntlr4CppSplit:        {"RUN_ANTLR4_CPP_SPLIT"},
	stmtKindRunAntlr4Python2:         {"RUN_ANTLR4_PYTHON2", "RUN_ANTLR4_PYTHON3"},
	stmtKindRunAntlr:                 {"RUN_ANTLR", "RUN_ANTLR4"},
	stmtKindRunProgram:               {"RUN_PROGRAM", "RUN_PY3_PROGRAM"},
	stmtKindRunPython3:               {"RUN_PYTHON3"},
	stmtKindRunLua:                   {"RUN_LUA"},
	stmtKindSplitCodegen:             {"SPLIT_CODEGEN"},
	stmtKindBaseCodegen:              {"BASE_CODEGEN"},
	stmtKindStructCodegen:            {"STRUCT_CODEGEN"},
	stmtKindFromSandbox:              {"FROM_SANDBOX"},
	stmtKindResource:                 {"RESOURCE"},
	stmtKindResourceFiles:            {"RESOURCE_FILES"},
	stmtKindAllResourceFiles:         {"ALL_RESOURCE_FILES"},
	stmtKindAllResourceFilesFromDirs: {"ALL_RESOURCE_FILES_FROM_DIRS"},
}

var stmtKinds = func() []uint8 {
	var ids []STR
	var kinds []uint8

	for kind, names := range stmtKindNames {
		for _, name := range names {
			ids = append(ids, internStr(name))
			kinds = append(kinds, uint8(kind))
		}
	}

	out := make([]uint8, slices.Max(ids)+1)

	for i, id := range ids {
		out[id] = kinds[i]
	}

	return out
}()

const (
	splitCodegenDefaultOutNum = 25
	splitCodegenStreamCount   = 5
	structCodegenTool         = "kernel/struct_codegen/codegen_tool"
)

const (
	ckIdent CondKind = iota
	ckString
	ckInt
	ckNot
	ckAnd
	ckOr
	ckEq
	ckLt
	ckStartsWith
	ckMatches
	ckVersionCmp
	ckDefined
	ckUnsupportedOp
	ckConfEq
	ckConfIdent
	ckGt
	ckEndsWith
	ckIsNum
)

const (
	tokEOF TokKind = iota
	tokIdent
	tokString
	tokWord
	tokLParen
	tokRParen
	tokInt
	tokEq
	tokLt
	tokLe
	tokNotEq
	tokGe
	tokGt
)

const (
	termTopLevel StmtTerminator = iota
	termIfBody
)

const (
	includeSeen includeEventKind = iota
	includeUnseen
	includeOnce
)

const (
	_ = iota
	stmtKindProgram
	stmtKindProtoSchema
	stmtKindDeclareExternalResource
	stmtKindPeerdir
	stmtKindSrcs
	stmtKindSet
	stmtKindEnd
	stmtKindJoinSrcs
	stmtKindAddincl
	stmtKindCflags
	stmtKindCxxflags
	stmtKindConlyflags
	stmtKindLdflags
	stmtKindSrcdir
	stmtKindGlobalSrcs
	stmtKindGenerateEnumSerialization
	stmtKindAliceGenerateNoexceptEnumSerialization
	stmtKindGenerateEnumSerializationWithHeader
	stmtKindDefault
	stmtKindConfigureFile
	stmtKindCreateBuildinfoFor
	stmtKindRunAntlr4Cpp
	stmtKindRunAntlr4CppSplit
	stmtKindRunAntlr4Python2
	stmtKindRunAntlr
	stmtKindRunProgram
	stmtKindRunPython3
	stmtKindRunLua
	stmtKindSplitCodegen
	stmtKindBaseCodegen
	stmtKindStructCodegen
	stmtKindFromSandbox
	stmtKindResource
	stmtKindResourceFiles
	stmtKindAllResourceFiles
	stmtKindAllResourceFilesFromDirs
)

func strKeySet(words ...string) BitSet {
	var out BitSet

	for _, w := range words {
		out.add(uint32(internStr(w)))
	}

	return out
}

type MakeFile struct {
	IncludeOnce bool
	Path        string
	Stmts       []Stmt
}

type Stmt interface {
	stmtMarker()
}

type ModuleStmt struct {
	Name   TOK
	Schema bool
	Args   []ANY
	Line   int
	Prefix string
	// The module of the configuration the statement names when it is not Name itself but a
	// module derived from it there (module ABI_ARCHIVE: YQL_INTERNALIZED_LIBRARY_FAT {...}).
	Conf STR
}

type MacroGuardStmt struct {
	Name STR
}

type PeerdirStmt struct {
	Paths    []ANY
	Line     int
	Implicit bool
}

type DeclareResourceStmt struct {
	Macro TOK
	Args  []ANY
	Line  int
}

type SrcsStmt struct {
	Sources []ANY
	Line    int
}

type SetStmt struct {
	Name         string
	NameEnv      ENV
	Value        STR
	Plain        bool
	LexicalValue string
	Line         int
	Private      bool
}

func newSetStmt(name string, nameEnv ENV, value string, line int) *SetStmt {
	return &SetStmt{Name: name, NameEnv: nameEnv, Value: internStr(value), Plain: setValuePlain(value), Line: line}
}

func newSetStmtID(name string, nameEnv ENV, value STR, line int) *SetStmt {
	return &SetStmt{Name: name, NameEnv: nameEnv, Value: value, Plain: setValuePlain(value.string()), Line: line}
}

func setValuePlain(value string) bool {
	return strings.IndexByte(value, '$') < 0 && strings.IndexByte(value, '\\') < 0
}

type EndStmt struct {
	Line int
}

type IncludeStmt struct {
	File string
	Path string
	Line int
	id   uint32
}

func (*IncludeStmt) stmtMarker() {
}

type MissingIncludeStmt struct {
	File string
	Path string
	Line int
}

type ConfigureErrorStmt struct {
	Name  string
	Error string
	Line  int
}

type UnknownStmt struct {
	Name        TOK
	Raw         STR
	Args        []ANY
	LexicalArgs []ANY
	Body        []Stmt
	Line        int
	Internal    bool
	Expanded    bool
	Private     bool
	// A call of a flattened body that selects a member of a family: it bears the name of the
	// member (Conf.member), and the module does not ignore it by the generic one.
	Member bool
	// The makefile the statement is read from, an included one too (its position is the
	// place of a syntax error the statement raises).
	File STR
}

type IfStmt struct {
	Cond []CondNode
	Then []Stmt
	Else []Stmt
	Line int
}

type JoinSrcsStmt struct {
	OutputName string
	Sources    []ANY
	Line       int
	Seq        int
}

type AddInclStmt struct {
	GlobalPaths       []ANY
	OneLevelPaths     []ANY
	OwnPaths          []ANY
	CythonPaths       []ANY
	CythonGlobalPaths []ANY
	AsmPaths          []ANY
	ProtoPaths        []ANY
	ProtoGlobalPaths  []ANY
	ProtoAllPaths     []ANY
	FlatcPaths        []ANY
	FlatcGlobalPaths  []ANY
	SwigPaths         []ANY
	SwigGlobalPaths   []ANY
	ScPaths           []ANY
	ScGlobalPaths     []ANY
	ScExportPaths     []ANY
	UserGlobalPaths   []ANY
	AllPaths          []ANY
	Line              int
	diag              *addInclDiag
}

type CFlagsStmt struct {
	Flags  []ANY
	Line   int
	Global bool
	File   STR
}

type CXXFlagsStmt struct {
	Flags []ANY
	Line  int
	File  STR
}

type CONLYFlagsStmt struct {
	Flags []ANY
	Line  int
	File  STR
}

type LDFlagsStmt struct {
	Flags []ANY
	Line  int
}

type SrcDirStmt struct {
	Dirs []ANY
	Line int
}

type GlobalSrcsStmt struct {
	Sources []ANY
	Line    int
}

type GenerateEnumSerializationStmt struct {
	Macro   STR
	Header  ANY
	Variant string
	Line    int
	DeclSeq int
}

type DefaultVarStmt struct {
	VarName string
	NameEnv ENV
	Value   string
	ValueID STR
	Line    int
	Private bool
}

type RunProgramStmt struct {
	KV             *KV
	CallArgs       []ANY
	ToolPath       ANY
	Args           []ANY
	INFiles        []ANY
	INNoParse      int
	OUTFiles       []ANY
	OUTNoAutoFiles []ANY
	StdoutFile     *ANY
	StdoutNoAuto   bool
	EnvPairs       []ANY
	CWD            *ANY
	OutputIncludes []ANY
	InducedDeps    []ANY
	ToolPaths      []ANY
	Line           int
	DeclSeq        int
}

type SplitCodegenStmt struct {
	DeclSeq        int
	ToolPath       ANY
	Prefix         ANY
	Opts           []ANY
	OutNum         int
	OutputIncludes []ANY
	Line           int
}

type BaseCodegenStmt struct {
	DeclSeq        int
	ToolPath       ANY
	Prefix         ANY
	Opts           []ANY
	OutputIncludes []ANY
	Macro          STR
	Line           int
}

type FromSandboxStmt struct {
	DeclSeq    int
	ResourceId ANY
	ArchiveExtraction
	File bool
	Line int
}

type ArchiveExtraction struct {
	OUTFiles       []ANY
	OUTNoAutoFiles []ANY
	OutputIncludes []ANY
	InducedDeps    []ANY
	Renames        []ANY
	Executable     bool
	Prefix         string
}

type RunPythonStmt struct {
	DeclSeq        int
	KV             *KV
	Lua            bool
	ScriptPath     ANY
	Args           []ANY
	INFiles        []ANY
	INNoParse      int
	OUTFiles       []ANY
	OUTNoAutoFiles []ANY
	OUTGlobalFiles []ANY
	StdoutFile     *ANY
	StdoutNoAuto   bool
	EnvPairs       []ANY
	CWD            *ANY
	ToolPaths      []ANY
	OutputIncludes []ANY
	InducedDeps    []ANY
	Line           int
	// The arguments as the makefile gives them: the call is rendered from the .CMD of its
	// macro when they are set.
	Raw []ANY
}

type ConfigureFileStmt struct {
	Src     string
	Dst     string
	Line    int
	DeclSeq int
	BadArgs []string
}

type CreateBuildInfoStmt struct {
	OutputHeader string
	Line         int
}

type RunAntlr4CppStmt struct {
	Grammar        ANY
	Options        []ANY
	Visitor        bool
	Listener       bool
	OutputIncludes []ANY
	Line           int
}

type RunAntlr4CppSplitStmt struct {
	Options        []ANY
	Lexer          ANY
	Parser         ANY
	Visitor        bool
	Listener       bool
	OutputIncludes []ANY
	Line           int
}

type RunAntlrStmt struct {
	Macro          string
	Args           []ANY
	INFiles        []ANY
	OUTFiles       []ANY
	OUTNoAutoFiles []ANY
	CWD            *ANY
	OutputIncludes []ANY
	GrammarFiles   []ANY
	GrammarCwd     *ANY
	Line           int
}

type ResourcePair struct {
	Path string
	Key  string
}

type ResourceStmt struct {
	Args []ANY
	Line int
}

type ResourceFilesStmt struct {
	Args []ANY
	Line int
}

type AllResourceFilesStmt struct {
	Args     []ANY
	FromDirs bool
	Line     int
}

type CondKind uint8

type CondNode struct {
	Kind CondKind
	Name string
	Env  ENV
	Ival int
	L, R int32
}

type ParseError struct {
	File        string
	Line        int
	Col         int
	Message     string
	Lexer       bool
	IncludeLoop []string
}

func (e *ParseError) error() string {
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Message)
}

func (e *ParseError) Error() string {
	return e.error()
}

func parseFileClean(fs *Tree, key STR, memos *IncludeMemos) (mf *MakeFile, err error) {
	exc := try(func() {
		src := fs.openMakefile(key)

		defer fs.closeMakefile(&src)

		st := acquireIncludeState(memos)

		defer releaseIncludeState(st)

		mf = parseInternalWithState(fs, key, &src, nil, st)
	})

	if exc != nil {
		err = exc.asError()
		mf = nil
	}

	return mf, err
}

func readChunksForParse(chunks [][]byte) *[]byte {
	bp := parseBufPool.Get().(*[]byte)

	*bp = (*bp)[:0]

	for _, chunk := range chunks {
		*bp = append(*bp, chunk...)
	}

	return bp
}

func releaseParseBuf(bp *[]byte) {
	parseBufPool.Put(bp)
}

type TokKind int

type Token struct {
	kind      TokKind
	id        STR
	raw       STR
	line      int
	col       int
	n         int
	lineOff   int
	endRow    int32
	endCol    int32
	lead      byte
	backslash bool
}

func newToken(kind TokKind, text []byte, line, col int) Token {
	tok := Token{kind: kind, id: internBytes(text), line: line, col: col, n: len(text)}

	if len(text) != 0 {
		tok.lead = text[0]
	}

	if kind == tokString {
		tok.backslash = bytes.IndexByte(text, '\\') >= 0
	}

	return tok
}

func (t Token) string() string {
	return t.id.string()
}

type Lexer struct {
	name     string
	src      []byte
	pos      int
	line     int
	col      int
	prevByte byte
	tokBuf   []byte
	inArgs   bool
	tape     *MakeTape
	orig     []byte
	lineOff  int
}

func (l *Lexer) throwParse(line, col int, format string, args ...any) {
	pe := &ParseError{
		File:    l.name,
		Line:    line,
		Col:     col,
		Message: fmt.Sprintf(format, args...),
	}

	newException(pe).throw()
}

func (l *Lexer) throwLexer(line, col int, format string, args ...any) {
	newException(&ParseError{File: l.name, Line: line, Col: col, Message: fmt.Sprintf(format, args...), Lexer: true}).throw()
}

func (l *Lexer) lexError(line, col int, format string, args ...any) {
	pe := &ParseError{File: l.name, Line: line, Col: col, Message: fmt.Sprintf(format, args...), Lexer: true}

	if l.tape != nil {
		l.tape.fail(pe)
	}

	newException(pe).throw()
}

func (l *Lexer) advance() byte {
	b := l.src[l.pos]

	l.pos++

	switch {
	case b == '\n':
		l.line++
		l.col = 1
		l.prevByte = b
		l.lineOff = l.pos
	default:
		l.col++
		l.prevByte = b
	}

	return b
}

func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isIdentStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentCont(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func (l *Lexer) isWordByte(b byte) bool {
	kind := wordBytes[b]

	return kind == 1 || kind == 2 && l.inArgs
}

func (l *Lexer) skipTrivia() {
	for l.pos < len(l.src) {
		b := l.src[l.pos]

		switch {
		case isWhitespace(b):
			l.advance()
		case b == '#' && commentBoundary(l.prevByte):
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.advance()
			}

			if l.pos == len(l.src) {
				l.lexError(l.line, l.col, "comment without a line end")
			}
		default:
			return
		}
	}
}

func commentBoundary(prev byte) bool {
	if prev == 0 {
		return true
	}

	if prev == '(' {
		return true
	}

	return isWhitespace(prev)
}

func (l *Lexer) next() Token {
	if l.tape != nil && l.tape.replaying {
		return l.tape.next(l.name)
	}

	l.skipTrivia()

	start, lineOff := l.pos, l.lineOff
	tok := l.readToken()

	tok.lineOff = lineOff

	if (tok.kind == tokIdent || tok.kind == tokWord || tok.kind == tokInt) && l.pos-start != tok.n {
		tok.raw = internBytes(l.src[start:l.pos])
	}

	if l.tape != nil {
		l.tape.record(tok)
	}

	return tok
}

func (l *Lexer) readToken() Token {
	l.skipTrivia()

	if l.pos >= len(l.src) {
		return Token{kind: tokEOF, line: l.line, col: l.col}
	}

	startLine, startCol := l.line, l.col
	b := l.src[l.pos]

	switch {
	case b == '(':
		l.advance()

		return Token{kind: tokLParen, line: startLine, col: startCol}
	case b == ')':
		l.advance()

		return Token{kind: tokRParen, line: startLine, col: startCol}
	case b == '"' || b == '\'':
		return l.readString(startLine, startCol, b)
	case b == '<' && !l.inArgs:
		l.advance()

		if l.pos < len(l.src) && l.src[l.pos] == '=' {
			l.advance()

			return Token{kind: tokLe, line: startLine, col: startCol}
		}

		return Token{kind: tokLt, line: startLine, col: startCol}
	case b == '>' && !l.inArgs:

		l.advance()

		if l.pos < len(l.src) && l.src[l.pos] == '=' {
			l.advance()

			return Token{kind: tokGe, line: startLine, col: startCol}
		}

		return Token{kind: tokGt, line: startLine, col: startCol}
	case b == '=' && !l.inArgs && l.pos+1 < len(l.src) && l.src[l.pos+1] == '=':

		l.advance()
		l.advance()

		return Token{kind: tokEq, line: startLine, col: startCol}
	case b == '!' && !l.inArgs && l.pos+1 < len(l.src) && l.src[l.pos+1] == '=':

		l.advance()
		l.advance()

		return Token{kind: tokNotEq, line: startLine, col: startCol}
	case b >= '0' && b <= '9':
		return l.readNumberOrWord(startLine, startCol)
	case isIdentStart(b):
		return l.readIdentOrWord(startLine, startCol)
	case l.isWordByte(b):
		return l.readWord(startLine, startCol)
	default:

		l.advance()
		l.lexError(startLine, startCol, "unexpected character %q", b)

		return Token{}
	}
}

func (l *Lexer) readString(startLine, startCol int, quote byte) Token {
	l.advance()

	start := l.pos

	for pos := start; pos < len(l.src); pos++ {
		switch l.src[pos] {
		case quote:
			l.pos = pos + 1
			l.col += pos - start + 1
			l.prevByte = quote

			return newToken(tokString, l.src[start:pos], startLine, startCol)
		case '\\', '\n', '\r':
			goto slow
		}
	}

slow:

	buf := l.tokBuf[:0]

	for {
		if l.pos >= len(l.src) {
			l.lexError(startLine, startCol, "unterminated string")
		}

		b := l.src[l.pos]

		if b == quote {
			l.advance()

			l.tokBuf = buf

			return newToken(tokString, buf, startLine, startCol)
		}

		if b == '\\' && l.pos+1 < len(l.src) {
			buf = append(buf, l.advance())
			buf = append(buf, l.advance())

			continue
		}

		buf = append(buf, l.advance())
	}
}

func (l *Lexer) appendQuotedSegment(buf []byte, quote byte, startLine, startCol int) []byte {
	l.advance()

	for {
		if l.pos >= len(l.src) {
			l.lexError(startLine, startCol, "unterminated string")
		}

		b := l.src[l.pos]

		if b == quote {
			l.advance()

			return buf
		}

		if b == '\\' && l.pos+1 < len(l.src) {
			buf = append(buf, l.advance())
			buf = append(buf, l.advance())

			continue
		}

		buf = append(buf, l.advance())
	}
}

func (l *Lexer) readIdentOrWord(startLine, startCol int) Token {
	start := l.pos
	pos := start
	pureIdent := true
	complex := false

	for pos < len(l.src) {
		b := l.src[pos]

		if (b == '\\' && pos+1 < len(l.src)) || !l.inArgs && (b == '"' || b == '\'') {
			complex = true

			break
		}

		if isIdentCont(b) {
			pos++

			continue
		}

		if l.isWordByte(b) || b == '@' && pos > start {
			pureIdent = false
			pos++

			continue
		}

		break
	}

	if !complex {
		l.pos = pos
		l.col += pos - start
		l.prevByte = l.src[pos-1]

		kind := tokIdent

		if !pureIdent {
			kind = tokWord
		}

		return newToken(kind, l.src[start:pos], startLine, startCol)
	}

	buf := l.tokBuf[:0]

	pureIdent = true

	for l.pos < len(l.src) {
		b := l.src[l.pos]

		if b == '\\' && l.pos+1 < len(l.src) {
			pureIdent = false

			buf = append(buf, l.advance())
			buf = append(buf, l.advance())

			continue
		}

		if isIdentCont(b) {
			buf = append(buf, l.advance())

			continue
		}

		if l.isWordByte(b) || (b == '@' && len(buf) > 0) {
			pureIdent = false
			buf = append(buf, l.advance())

			continue
		}

		if (b == '"' || b == '\'') && len(buf) > 0 {
			pureIdent = false
			buf = l.appendQuotedSegment(buf, b, startLine, startCol)

			continue
		}

		break
	}

	l.tokBuf = buf

	kind := tokIdent

	if !pureIdent {
		kind = tokWord
	}

	return newToken(kind, buf, startLine, startCol)
}

func (l *Lexer) dollarParenPrefix() int {
	if !l.inArgs || l.pos+2 >= len(l.src) || l.src[l.pos] != '$' || l.src[l.pos+1] != '(' {
		return 0
	}

	for pos := l.pos + 2; pos < len(l.src); pos++ {
		switch b := l.src[pos]; {
		case b == ')':
			if pos == l.pos+2 {
				return 0
			}

			return pos + 1 - l.pos
		case b == '(' || b == '#' || b == '\\' || isWhitespace(b):
			return 0
		}
	}

	return 0
}

func (l *Lexer) readWord(startLine, startCol int) Token {
	start := l.pos
	prefix := l.dollarParenPrefix()
	pos := start + prefix
	complex := false

	for pos < len(l.src) {
		b := l.src[pos]

		if (b == '\\' && pos+1 < len(l.src)) || !l.inArgs && (b == '"' || b == '\'') && pos > start {
			complex = true

			break
		}

		if !l.isWordByte(b) && !(b == '@' && pos > start) {
			break
		}

		pos++
	}

	if !complex {
		l.pos = pos
		l.col += pos - start
		l.prevByte = l.src[pos-1]

		return newToken(tokWord, l.src[start:pos], startLine, startCol)
	}

	buf := l.tokBuf[:0]

	for range prefix {
		buf = append(buf, l.advance())
	}

	for l.pos < len(l.src) {
		b := l.src[l.pos]

		if b == '\\' && l.pos+1 < len(l.src) {
			buf = append(buf, l.advance())
			buf = append(buf, l.advance())

			continue
		}

		if !l.inArgs && (b == '"' || b == '\'') && len(buf) > 0 {
			buf = l.appendQuotedSegment(buf, b, startLine, startCol)

			continue
		}

		if !l.isWordByte(b) && !(b == '@' && len(buf) > 0) {
			break
		}

		buf = append(buf, l.advance())
	}

	l.tokBuf = buf

	return newToken(tokWord, buf, startLine, startCol)
}

func (l *Lexer) readNumberOrWord(startLine, startCol int) Token {
	start := l.pos
	pos := start

	for pos < len(l.src) && l.src[pos] >= '0' && l.src[pos] <= '9' {
		pos++
	}

	kind := tokInt

	if pos < len(l.src) && l.isWordByte(l.src[pos]) {
		kind = tokWord

		for pos < len(l.src) && l.isWordByte(l.src[pos]) {
			if l.src[pos] == '\\' && pos+1 < len(l.src) {
				return l.readWord(startLine, startCol)
			}

			pos++
		}
	}

	l.pos = pos
	l.col += pos - start
	l.prevByte = l.src[pos-1]

	return newToken(kind, l.src[start:pos], startLine, startCol)
}

func parseInternalWithState(fs *Tree, nameID STR, source *MakeSource, stack []string, includes *IncludeState) *MakeFile {
	name := nameID.string()
	src := bytes.TrimPrefix(source.text(), []byte{0xEF, 0xBB, 0xBF})
	p := parserPool.Get().(*Parser)
	lex := p.lex
	tokBuf := lex.tokBuf
	condScratch := p.condScratch
	condTokBuf := p.condTokBuf

	defer parserPool.Put(p)

	*lex = Lexer{name: name, src: src, line: 1, col: 1, tokBuf: tokBuf[:0], tape: source.tape, orig: source.text()}

	argScratch := p.argScratch
	stmtScratch := scrubCap(p.stmtScratch)

	*p = Parser{lex: lex, name: name, nameID: nameID, includeStack: stack, includes: includes, fs: fs, condScratch: condScratch[:0], condTokBuf: condTokBuf[:0], argScratch: argScratch[:0], stmtScratch: stmtScratch}
	includes.chain = append(includes.chain, nameID)

	defer func() { includes.chain = includes.chain[:len(includes.chain)-1] }()

	mf := astOne(astFiles, MakeFile{Path: name})

	mf.Stmts, _ = p.parseStmts(termTopLevel)
	mf.IncludeOnce, _ = includes.once.get(uint64(nameID.strID()))

	source.done, source.ends = true, p.ends

	return mf
}

type IncludeState struct {
	once   *IntSet
	memos  *IncludeMemos
	events []includeEvent
	chain  []STR
	added  []STR
}

type includeEventKind uint8

type includeEvent struct {
	file STR
	kind includeEventKind
}

type includeMemo struct {
	stmts  []Stmt
	events []includeEvent
}

type IncludeMemos struct {
	byTarget map[STR][]*includeMemo
}

func newIncludeMemos() *IncludeMemos {
	return &IncludeMemos{byTarget: map[STR][]*includeMemo{}}
}

func acquireIncludeState(memos *IncludeMemos) *IncludeState {
	st := includeStatePool.Get().(*IncludeState)

	st.once.reset()

	st.memos = memos
	st.events = st.events[:0]
	st.chain = st.chain[:0]

	return st
}

func (st *IncludeState) note(file STR, kind includeEventKind) {
	st.events = append(st.events, includeEvent{file: file, kind: kind})
}

func (st *IncludeState) replay(m *includeMemo) bool {
	st.added = st.added[:0]

	for _, e := range m.events {
		if e.kind == includeOnce {
			st.added = append(st.added, e.file)

			continue
		}

		seen, _ := st.once.get(uint64(e.file.strID()))

		seen = seen || slices.Contains(st.added, e.file)

		if seen != (e.kind == includeSeen) || !seen && slices.Contains(st.chain, e.file) {
			return false
		}
	}

	for _, f := range st.added {
		st.once.put(uint64(f.strID()), true)
	}

	st.events = append(st.events, m.events...)

	return true
}

func releaseIncludeState(st *IncludeState) {
	includeStatePool.Put(st)
}

type StmtTerminator int

func (p *Parser) takeStmts(mark int) []Stmt {
	out := astStmts.list(p.stmtScratch[mark:]...)

	p.stmtScratch = p.stmtScratch[:mark]

	return out
}

func (p *Parser) parseStmts(term StmtTerminator) (stmts []Stmt, endTok Token) {
	mark := len(p.stmtScratch)

	for {
		tok := p.lex.next()

		if tok.kind == tokEOF {
			return p.takeStmts(mark), tok
		}

		if tok.kind != tokIdent && !(tok.kind == tokWord && isIdentShapedName(tok.string())) {
			p.lex.throwLexer(tok.line, tok.col, "expected macro name, got %s", describeToken(tok))
		}

		if p.lex.tape != nil {
			p.lex.statementEnd(&tok)
			p.ends = append(p.ends, StmtEnd{line: int32(tok.line), name: tok.id, row: tok.endRow, col: tok.endCol})
		}

		if term == termIfBody && (tok.id == kwELSE || tok.id == kwELSEIF || tok.id == kwENDIF) {
			return p.takeStmts(mark), tok
		}

		p.parseMacroInto(tok)
	}
}

func (p *Parser) parseMacroInto(nameTok Token) {
	switch nameTok.id {
	case kwIF:
		st := p.parseIf(nameTok)

		p.stmtScratch = append(p.stmtScratch, st)

		return
	case kwINCLUDE:
		p.expandInclude(nameTok)

		return
	case kwINCLUDE_ONCE:
		p.applyIncludeOnce(nameTok)

		return
	}

	var lexical []ANY
	var capture *[]ANY

	if capturesLexicalArgs(nameTok.id) {
		capture = &lexical
	}

	args := p.parseMacroArgsLexical(nameTok, capture)

	p.stmtScratch = appendMacroCallStmts(p.stmtScratch, nameTok.id, args, lexical, nameTok.line, func(format string, a ...any) {
		p.lex.throwParse(nameTok.line, nameTok.col, format, a...)
	})

	// The makefile reader of ymake (devtools/ymake/lang/makefile_reader.cpp) reports an
	// exception of a statement at its place in the file being read, an included one too,
	// which the statements spliced in from an INCLUDE would otherwise lose.
	switch st := p.stmtScratch[len(p.stmtScratch)-1].(type) {
	case *UnknownStmt:
		st.File = p.nameID
	case *CFlagsStmt:
		st.File = p.nameID
	case *CXXFlagsStmt:
		st.File = p.nameID
	case *CONLYFlagsStmt:
		st.File = p.nameID
	}

	// A setter of a makefile that names a variable starting with an underscore may only
	// write it when the configuration lets it (TEvalContext::VarStatement): the statement
	// is marked here and judged against the configuration where it is applied.
	if len(args) > 0 && makefileSetter(nameTok.id) && strings.HasPrefix(args[0].string(), "_") {
		switch st := p.stmtScratch[len(p.stmtScratch)-1].(type) {
		case *SetStmt:
			st.Private = true
		case *DefaultVarStmt:
			st.Private = true
		case *UnknownStmt:
			st.Private = true
		}
	}

	if nameTok.lead != '_' {
		return
	}

	if u, ok := p.stmtScratch[len(p.stmtScratch)-1].(*UnknownStmt); ok {
		u.Internal = true
	}
}

func makefileSetter(name STR) bool {
	switch name {
	case kwSET, tokSetAppend.str(), tokSetAppendWithGlobal.str(), kwDEFAULT, tokEnable.str(), tokDisable.str():
		return true
	}

	return false
}

func capturesLexicalArgs(nameID STR) bool {
	return nameID == strRunJavaProgram || nameID == kwSET || nameID == tokSetAppend.str() || nameID == tokNoCheckImports.str() ||
		nameID == tokPySrcs.str() || nameID == tokTestSrcs.str()
}

func appendMacroCallStmts(out []Stmt, nameID STR, args, lexical []ANY, line int, fail func(format string, a ...any)) []Stmt {
	if nameID == tokCppEnumsSerialization.str() {
		for i := 0; i < len(args); i++ {
			if args[i] == kwNAMESPACE.any() {
				i++

				continue
			}

			out = append(out, astOne(astEnumSers, GenerateEnumSerializationStmt{Macro: kwGENERATE_ENUM_SERIALIZATION_WITH_HEADER, Header: args[i], Variant: "with_header", Line: line}))
		}

		return out
	}

	stmt := buildStmtForID(nameID, args, line, fail)

	if len(lexical) != 0 && capturesLexicalArgs(nameID) {
		if set, ok := stmt.(*SetStmt); ok {
			set.LexicalValue = strings.Join(anyStrs(lexical[1:]), " ")
		} else {
			stmt.(*UnknownStmt).LexicalArgs = lexical
		}
	}

	return append(out, stmt)
}

func (p *Parser) applyIncludeOnce(nameTok Token) {
	args := p.parseMacroArgs(nameTok)
	enabled := true

	report := func(msg string) {
		p.stmtScratch = append(p.stmtScratch, &ConfigureErrorStmt{Name: "INCLUDE_ONCE", Error: "[[alt1]]INCLUDE_ONCE[[rst]] " + msg, Line: nameTok.line})
	}

	if len(args) > 1 {
		report("shall have 1 argument at most")
	}

	if len(args) > 0 {
		if value := args[0].string(); !utilIsTrue(value) {
			if enabled = !utilIsFalse(value); enabled {
				report("unexpected value [[imp]]" + value + "[[rst]] expected boolean constant")
			}
		}
	}

	state := int8(2)

	if enabled {
		state = 1
	}

	if p.includeOnce != 0 && p.includeOnce != state {
		report("attempt to alter behavior that was previously set explicitly")
	}

	p.includeOnce = state

	if !enabled {
		return
	}

	p.includes.once.put(uint64(p.nameID.strID()), true)
	p.includes.note(p.nameID, includeOnce)
}

func (p *Parser) parseMacroArgs(nameTok Token) []ANY {
	return p.parseMacroArgsLexical(nameTok, nil)
}

func (p *Parser) parseMacroArgsLexical(nameTok Token, lexical *[]ANY) []ANY {
	scratch := p.argScratch[:0]

	defer func() { p.argScratch = scratch[:0] }()

	lp := p.lex.next()

	if lp.kind != tokLParen {
		p.lex.throwLexer(lp.line, lp.col, "expected '(' after macro name %q, got %s", nameTok.string(), describeToken(lp))
	}

	p.lex.inArgs = true

	defer func() { p.lex.inArgs = false }()

	lexicalArgs := nameTok.id == kwIF || nameTok.id == kwELSEIF || nameTok.id == kwCFLAGS || nameTok.id == tokGlobalCflags.str() || nameTok.id == kwCXXFLAGS || nameTok.id == kwCONLYFLAGS || nameTok.id == kwLDFLAGS || nameTok.id == kwRESOURCE || nameTok.id == tokUseRecipe.str() || nameTok.id == tokEnv.str() || nameTok.id == kwRUN_PROGRAM || nameTok.id == kwRUN_PY3_PROGRAM || nameTok.id == tokRun.str() || nameTok.id == tokDeclareInDirs.str()

	for {
		tok := p.lex.next()

		switch tok.kind {
		case tokRParen:
			if len(scratch) == 0 {
				return nil
			}

			return astArgs.list(scratch...)
		case tokEOF:
			p.lex.throwLexer(nameTok.line, nameTok.col, "unterminated macro call %q (missing ')')", nameTok.string())
		case tokIdent, tokWord, tokString, tokInt:
			value := tok.id

			if lexical != nil || lexicalArgs {
				if tok.kind == tokString {
					if tok.backslash {
						value = internStr(strings.ReplaceAll(tok.string(), "\\", ""))
					}
				} else if tok.raw != 0 {
					value = tok.raw
				}
			}

			if lexicalArgs {
				scratch = append(scratch, value.any())
			} else {
				scratch = append(scratch, tok.id.any())
			}

			if lexical != nil {
				*lexical = append(*lexical, value.any())
			}
		case tokLParen:
			p.lex.throwLexer(tok.line, tok.col, "unexpected '(' inside macro call %q", nameTok.string())
		}
	}
}

func isIdentShapedName(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		isLetter := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		isDigit := b >= '0' && b <= '9'

		if i == 0 {
			if !isLetter && b != '_' {
				return false
			}

			continue
		}

		if !isLetter && !isDigit && b != '_' {
			return false
		}
	}

	return true
}

type Parser struct {
	lex          *Lexer
	name         string
	nameID       STR
	includeStack []string
	includes     *IncludeState
	fs           *Tree
	condScratch  []CondNode
	condTokBuf   []Token
	argScratch   []ANY
	stmtScratch  []Stmt
	includeOnce  int8
	ends         []StmtEnd
}

func stmtKindOf(name STR) uint8 {
	if int(name) < len(stmtKinds) {
		return stmtKinds[name]
	}

	return 0
}

func buildStmtForID(nameID STR, args []ANY, line int, fail func(format string, a ...any)) Stmt {
	name := nameID.string()

	switch stmtKindOf(nameID) {
	case stmtKindProgram:
		return astOne(astModules, ModuleStmt{Name: internTokSTR(nameID), Args: args, Line: line})
	case stmtKindProtoSchema:

		return astOne(astModules, ModuleStmt{Name: tokProtoLibrary, Schema: true, Args: args, Line: line})
	case stmtKindDeclareExternalResource:
		return &DeclareResourceStmt{Macro: internTokSTR(nameID), Args: args, Line: line}
	case stmtKindPeerdir:
		return astOne(astPeerdirs, PeerdirStmt{Paths: args, Line: line})
	case stmtKindSrcs:
		return astOne(astSrcs, SrcsStmt{Sources: args, Line: line})
	case stmtKindSet:
		if len(args) == 0 {
			fail("SET expects at least 1 argument (name), got %d", len(args))
		}

		value := strEmpty

		if len(args) > 1 {
			value = joinAnysSTR(args[1:], " ")
		}

		return astOne(astSets, SetStmt{Name: args[0].string(), NameEnv: internEnvSTR(args[0].str()), Value: value, Plain: setValuePlain(value.string()), Line: line})
	case stmtKindEnd:
		return astOne(astEnds, EndStmt{Line: line})
	case stmtKindJoinSrcs:
		if len(args) == 0 {
			fail("JOIN_SRCS expects at least one argument (the output name)")
		}

		sources := astArgs.list(args[1:]...)

		return &JoinSrcsStmt{OutputName: args[0].string(), Sources: sources, Line: line}
	case stmtKindAddincl:
		stmt := splitAddInclPaths(args)

		stmt.Line = line

		return stmt
	case stmtKindCflags:
		return astOne(astCFlags, CFlagsStmt{Flags: args, Line: line, Global: name == "GLOBAL_CFLAGS"})
	case stmtKindCxxflags:
		return astOne(astCXXFlags, CXXFlagsStmt{Flags: args, Line: line})
	case stmtKindConlyflags:
		return &CONLYFlagsStmt{Flags: args, Line: line}
	case stmtKindLdflags:
		return &LDFlagsStmt{Flags: append([]ANY(nil), args...), Line: line}
	case stmtKindSrcdir:
		return &SrcDirStmt{Dirs: append([]ANY(nil), args...), Line: line}
	case stmtKindGlobalSrcs:
		return &GlobalSrcsStmt{Sources: append([]ANY(nil), args...), Line: line}
	case stmtKindGenerateEnumSerialization:
		if len(args) != 1 {
			fail("GENERATE_ENUM_SERIALIZATION expects exactly 1 argument (header path), got %d", len(args))
		}

		return astOne(astEnumSers, GenerateEnumSerializationStmt{Macro: kwGENERATE_ENUM_SERIALIZATION, Header: args[0], Variant: "plain", Line: line})
	case stmtKindAliceGenerateNoexceptEnumSerialization:
		if len(args) != 1 {
			fail("ALICE_GENERATE_NOEXCEPT_ENUM_SERIALIZATION expects exactly 1 argument (header path), got %d", len(args))
		}

		return astOne(astEnumSers, GenerateEnumSerializationStmt{Macro: strAliceGenerateNoexceptEnumSerialization, Header: args[0], Variant: "noexcept_header", Line: line})
	case stmtKindGenerateEnumSerializationWithHeader:
		if len(args) != 1 {
			fail("GENERATE_ENUM_SERIALIZATION_WITH_HEADER expects exactly 1 argument (header path), got %d", len(args))
		}

		return &GenerateEnumSerializationStmt{Macro: kwGENERATE_ENUM_SERIALIZATION_WITH_HEADER, Header: args[0], Variant: "with_header", Line: line}
	case stmtKindDefault:
		if len(args) == 0 {
			fail("%s", varNameAssertion(kwDEFAULT))
		}

		varName := ""
		nameID := strEmpty
		valueID := strEmpty

		if len(args) >= 1 {
			nameID = args[0].textSTR()
			varName = nameID.string()
		}

		if len(args) >= 2 {
			valueID = joinAnysSTR(args[1:], " ")
		}

		return &DefaultVarStmt{VarName: varName, NameEnv: internEnvSTR(nameID), Value: valueID.string(), ValueID: valueID, Line: line}
	case stmtKindConfigureFile:

		if len(args) != 2 {
			return &ConfigureFileStmt{BadArgs: anyStrs(args), Line: line}
		}

		return &ConfigureFileStmt{Src: args[0].string(), Dst: args[1].string(), Line: line}
	case stmtKindCreateBuildinfoFor:

		if len(args) != 1 {
			fail("CREATE_BUILDINFO_FOR expects exactly 1 argument, got %d", len(args))
		}

		return &CreateBuildInfoStmt{OutputHeader: args[0].string(), Line: line}
	case stmtKindRunAntlr4Cpp:

		if len(args) == 0 {
			fail("RUN_ANTLR4_CPP expects at least 1 argument (grammar)")
		}

		return parseRunAntlr4Cpp(args, line)
	case stmtKindRunAntlr4CppSplit:

		if len(args) < 2 {
			fail("RUN_ANTLR4_CPP_SPLIT expects at least 2 arguments (lexer parser)")
		}

		return parseRunAntlr4CppSplit(args, line)
	case stmtKindRunAntlr4Python2:
		if len(args) == 0 {
			fail("%s expects a grammar", name)
		}

		return &RunAntlr4PythonStmt{Args: args, Version: strings.TrimPrefix(name, "RUN_ANTLR4_PYTHON"), Line: line}
	case stmtKindRunAntlr:
		if len(args) == 0 {
			fail("%s expects at least 1 argument", name)
		}

		return parseRunAntlr(args, Token{id: nameID, line: line})
	case stmtKindRunProgram:

		if len(args) == 0 {
			fail("%s expects at least 1 argument (tool path)", name)
		}

		return parseRunProgram(args, line)
	case stmtKindRunPython3:
		if len(args) == 0 {
			fail("RUN_PYTHON3 expects at least 1 argument (script path)")
		}

		return parseRunPython(args, line)
	case stmtKindRunLua:
		if len(args) == 0 {
			fail("RUN_LUA expects at least 1 argument (script path)")
		}

		stmt := parseRunPython(args, line)

		stmt.Lua = true

		return stmt
	case stmtKindSplitCodegen:
		if len(args) < 2 {
			fail("SPLIT_CODEGEN expects at least 2 arguments (tool prefix), got %d", len(args))
		}

		return parseSplitCodegen(args, line)
	case stmtKindBaseCodegen:
		if len(args) < 2 {
			fail("BASE_CODEGEN expects at least 2 arguments (tool prefix), got %d", len(args))
		}

		return parseBaseCodegen(args, line)
	case stmtKindStructCodegen:
		if len(args) != 1 {
			fail("STRUCT_CODEGEN expects exactly 1 argument (prefix), got %d", len(args))
		}

		return parseStructCodegen(args[0], line)
	case stmtKindFromSandbox:

		if len(args) == 0 {
			fail("FROM_SANDBOX expects at least 1 argument (resource id)")
		}

		return parseFromSandbox(args, line)
	case stmtKindResource:
		return &ResourceStmt{Args: args, Line: line}
	case stmtKindResourceFiles:
		return &ResourceFilesStmt{Args: astArgs.list(args...), Line: line}
	case stmtKindAllResourceFiles:
		if len(args) == 0 {
			fail("ALL_RESOURCE_FILES expects at least 1 argument (the extension)")
		}

		return &AllResourceFilesStmt{Args: astArgs.list(args...), Line: line}
	case stmtKindAllResourceFilesFromDirs:
		return &AllResourceFilesStmt{Args: astArgs.list(args...), FromDirs: true, Line: line}
	default:
		if assertion := varNameAssertion(nameID); assertion != "" && len(args) == 0 {
			fail("%s", assertion)
		}

		return astOne(astUnknowns, UnknownStmt{Name: internTokMaybeSTR(nameID), Raw: nameID, Args: args, Line: line})
	}
}

func varNameAssertion(nameID STR) string {
	switch nameID {
	case tokSetAppend.str():
		return "devtools/ymake/lang/eval_context.cpp:332: Assertion failed: !args.empty() -- need var name"
	case kwDEFAULT:
		return "devtools/ymake/lang/eval_context.cpp:338: Assertion failed: args.size() -- need var name"
	case tokEnable.str():
		return "devtools/ymake/lang/eval_context.cpp:342: Assertion failed: args.size() -- need var name"
	case tokDisable.str():
		return "devtools/ymake/lang/eval_context.cpp:345: Assertion failed: args.size() -- need var name"
	}

	return ""
}

func parseRunAntlr4Cpp(args []ANY, line int) *RunAntlr4CppStmt {
	stmt := &RunAntlr4CppStmt{Grammar: args[0], Line: line}
	includes := false

	for _, arg := range args[1:] {
		switch arg {
		case kwVISITOR.any():
			stmt.Visitor, includes = true, false
		case kwLISTENER.any():
			stmt.Listener, includes = true, false
		case kwOUTPUT_INCLUDES.any():
			includes = true
		default:
			if includes {
				stmt.OutputIncludes = append(stmt.OutputIncludes, arg)
			} else {
				stmt.Options = append(stmt.Options, arg)
			}
		}
	}

	return stmt
}

func parseRunAntlr4CppSplit(args []ANY, line int) *RunAntlr4CppSplitStmt {
	common := parseRunAntlr4Cpp(args[1:], line)

	return &RunAntlr4CppSplitStmt{
		Lexer: args[0], Parser: args[1], Line: line,
		Visitor: common.Visitor, Listener: common.Listener,
		OutputIncludes: common.OutputIncludes, Options: common.Options,
	}
}

func parseRunAntlr(args []ANY, nameTok Token) *RunAntlrStmt {
	stmt := &RunAntlrStmt{Macro: nameTok.string(), Line: nameTok.line}
	currentSection := kwARGS.any()

	for i := 0; i < len(args); i++ {
		tok := args[i]

		if runAntlrKeywords.has(uint32(tok.str())) {
			currentSection = tok

			continue
		}

		switch currentSection {
		case kwARGS.any():
			stmt.Args = append(stmt.Args, tok)
		case kwIN.any(), kwIN_NOPARSE.any(), kwIN_DEPS.any():
			stmt.INFiles = append(stmt.INFiles, tok)
		case kwOUT.any():
			stmt.OUTFiles = append(stmt.OUTFiles, tok)
		case kwOUT_NOAUTO.any():
			stmt.OUTNoAutoFiles = append(stmt.OUTNoAutoFiles, tok)
		case kwCWD.any():
			if stmt.CWD == nil {
				stmt.CWD = &tok
			}
		case kwGRAMMAR_FILES.any():
			stmt.GrammarFiles = append(stmt.GrammarFiles, tok)
		case kwGRAMMAR_CWD.any():
			if stmt.GrammarCwd == nil {
				stmt.GrammarCwd = &tok
			}
		case kwOUTPUT_INCLUDES.any(), kwINDUCED_DEPS.any(), kwTOOL.any(), kwENV.any():
			stmt.OutputIncludes = append(stmt.OutputIncludes, tok)
		}
	}

	return stmt
}

func parseFromSandbox(args []ANY, line int) *FromSandboxStmt {
	stmt := &FromSandboxStmt{Line: line, ArchiveExtraction: ArchiveExtraction{Prefix: "."}}
	section := ""

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case kwFILE.any():
			stmt.File = true
			section = ""
		case kwEXECUTABLE.any():
			stmt.Executable = true
			section = ""
		case kwAUTOUPDATED.any(), kwPREFIX.any(), kwSBR.any():
			section = args[i].string()
		case kwOUT.any():
			section = "OUT"
		case kwOUT_NOAUTO.any():
			section = "OUT_NOAUTO"
		case kwOUTPUT_INCLUDES.any():
			section = "OUTPUT_INCLUDES"
		case kwRENAME.any():
			section = "RENAME"
		case kwINDUCED_DEPS.any():
			section = "INDUCED_DEPS"
		default:
			switch section {
			case "":
				if stmt.ResourceId == 0 {
					stmt.ResourceId = args[i]
				}
			case "PREFIX":
				stmt.Prefix = args[i].string()
				section = ""
			case "AUTOUPDATED", "SBR":
				section = ""
			case "OUT":
				stmt.OUTFiles = append(stmt.OUTFiles, args[i])
			case "OUT_NOAUTO":
				stmt.OUTNoAutoFiles = append(stmt.OUTNoAutoFiles, args[i])
			case "OUTPUT_INCLUDES":
				stmt.OutputIncludes = append(stmt.OutputIncludes, args[i])
			case "INDUCED_DEPS":
				stmt.InducedDeps = append(stmt.InducedDeps, args[i])
			case "RENAME":
				stmt.Renames = append(stmt.Renames, args[i])
			}
		}
	}

	return stmt
}

func runProgramListSection(section ANY) int {
	switch section {
	case kwARGS.any():
		return 0
	case kwIN.any(), kwIN_DEPS.any():
		return 1
	case kwIN_NOPARSE.any():
		return 2
	case kwOUT.any():
		return 3
	case kwOUT_NOAUTO.any():
		return 4
	case kwENV.any():
		return 5
	case kwOUTPUT_INCLUDES.any():
		return 6
	case kwINDUCED_DEPS.any():
		return 7
	case kwTOOL.any():
		return 8
	}

	return -1
}

func parseRunProgram(args []ANY, line int) *RunProgramStmt {
	stmt := &RunProgramStmt{CallArgs: args, ToolPath: args[0], Line: line}
	i := 1
	currentSection := kwARGS.any()

	var counts [9]int

	section := 0

	for _, tok := range args[1:] {
		if runProgramKeywords.has(uint32(tok.str())) {
			section = runProgramListSection(tok)
		} else if section >= 0 {
			counts[section]++
		}
	}

	total := counts[0] + counts[1] + 2*counts[2] + counts[3] + counts[4] + counts[5] + counts[6] + counts[7] + counts[8]

	var backing []ANY

	if total != 0 {
		backing = make([]ANY, 0, total)
	}

	carve := func(n int) []ANY {
		if n == 0 {
			return nil
		}

		out := backing[len(backing) : len(backing) : len(backing)+n]

		backing = backing[:len(backing)+n]

		return out
	}

	stmt.Args = carve(counts[0])
	stmt.INFiles = carve(counts[1] + counts[2])

	noParse := carve(counts[2])

	stmt.OUTFiles = carve(counts[3])
	stmt.OUTNoAutoFiles = carve(counts[4])
	stmt.EnvPairs = carve(counts[5])
	stmt.OutputIncludes = carve(counts[6])
	stmt.InducedDeps = carve(counts[7])
	stmt.ToolPaths = carve(counts[8])

	for i < len(args) {
		tok := args[i]

		if runProgramKeywords.has(uint32(tok.str())) {
			currentSection = tok
			i++

			continue
		}

		switch currentSection {
		case kwARGS.any():
			stmt.Args = append(stmt.Args, tok)
		case kwIN.any(), kwIN_DEPS.any():
			stmt.INFiles = append(stmt.INFiles, tok)
		case kwIN_NOPARSE.any():
			noParse = append(noParse, tok)
		case kwOUT.any():
			stmt.OUTFiles = append(stmt.OUTFiles, tok)
		case kwOUT_NOAUTO.any():
			stmt.OUTNoAutoFiles = append(stmt.OUTNoAutoFiles, tok)
		case kwSTDOUT.any(), kwSTDOUT_NOAUTO.any():
			if stmt.StdoutFile == nil {
				stmt.StdoutFile = &tok
				stmt.StdoutNoAuto = currentSection == kwSTDOUT_NOAUTO.any()
			}
		case kwENV.any():
			stmt.EnvPairs = append(stmt.EnvPairs, tok)
		case kwCWD.any():
			if stmt.CWD == nil {
				stmt.CWD = &tok
			}
		case kwOUTPUT_INCLUDES.any():
			stmt.OutputIncludes = append(stmt.OutputIncludes, tok)
		case kwINDUCED_DEPS.any():
			stmt.InducedDeps = append(stmt.InducedDeps, tok)
		case kwTOOL.any():
			stmt.ToolPaths = append(stmt.ToolPaths, tok)
		}

		i++
	}

	stmt.INFiles = append(stmt.INFiles, noParse...)
	stmt.INNoParse = len(noParse)

	return stmt
}

func parseRunPython(args []ANY, line int) *RunPythonStmt {
	stmt := &RunPythonStmt{ScriptPath: args[0], Line: line, Raw: args}
	i := 1
	currentSection := kwARGS.any()

	var noParse []ANY

	for i < len(args) {
		tok := args[i]

		// RUN_PYTHON3 (build/ymake.core.conf) is the only RUN macro with OUT_GLOBAL, whose
		// files are ${hide;global;output:OUT_GLOBAL}: outputs of the command and global
		// sources of the module.
		if tok == kwOUT_GLOBAL.any() && !stmt.Lua {
			currentSection = tok
			i++

			continue
		}

		if runProgramKeywords.has(uint32(tok.str())) {
			currentSection = tok
			i++

			continue
		}

		switch currentSection {
		case kwARGS.any():
			stmt.Args = append(stmt.Args, tok)
		case kwIN.any(), kwIN_DEPS.any():
			stmt.INFiles = append(stmt.INFiles, tok)
		case kwIN_NOPARSE.any():
			noParse = append(noParse, tok)
		case kwOUT.any():
			stmt.OUTFiles = append(stmt.OUTFiles, tok)
		case kwOUT_NOAUTO.any():
			stmt.OUTNoAutoFiles = append(stmt.OUTNoAutoFiles, tok)
		case kwOUT_GLOBAL.any():
			stmt.OUTGlobalFiles = append(stmt.OUTGlobalFiles, tok)
		case kwSTDOUT.any(), kwSTDOUT_NOAUTO.any():
			if stmt.StdoutFile == nil {
				stmt.StdoutFile = &tok
				stmt.StdoutNoAuto = currentSection == kwSTDOUT_NOAUTO.any()
			}
		case kwENV.any():
			stmt.EnvPairs = append(stmt.EnvPairs, tok)
		case kwCWD.any():
			if stmt.CWD == nil {
				stmt.CWD = &tok
			}
		case kwTOOL.any():
			stmt.ToolPaths = append(stmt.ToolPaths, tok)
		case kwOUTPUT_INCLUDES.any():
			stmt.OutputIncludes = append(stmt.OutputIncludes, tok)
		case kwINDUCED_DEPS.any():
			stmt.InducedDeps = append(stmt.InducedDeps, tok)
		}

		i++
	}

	stmt.INFiles = append(stmt.INFiles, noParse...)
	stmt.INNoParse = len(noParse)

	return stmt
}

func parseSplitCodegen(args []ANY, line int) *SplitCodegenStmt {
	stmt := &SplitCodegenStmt{OutNum: splitCodegenDefaultOutNum, Line: line}

	var positional []ANY

	section := STR(0)

	for _, tok := range args {
		switch tok {
		case kwSplitOutNum.any():
			section = kwSplitOutNum

			continue
		case kwSplitOutputIncludes.any():
			section = kwSplitOutputIncludes

			continue
		}

		switch section {
		case kwSplitOutNum:
			if n, err := strconv.Atoi(tok.string()); err == nil {
				stmt.OutNum = n
			}

			section = 0
		case kwSplitOutputIncludes:
			stmt.OutputIncludes = append(stmt.OutputIncludes, tok)
		default:
			positional = append(positional, tok)
		}
	}

	if len(positional) > 0 {
		stmt.ToolPath = positional[0]
	}

	if len(positional) > 1 {
		stmt.Prefix = positional[1]
	}

	if len(positional) > 2 {
		stmt.Opts = positional[2:]
	}

	return stmt
}

func parseBaseCodegen(args []ANY, line int) *BaseCodegenStmt {
	stmt := &BaseCodegenStmt{ToolPath: args[0], Prefix: args[1], Line: line}

	if len(args) > 2 {
		stmt.Opts = args[2:]
	}

	return stmt
}

func parseStructCodegen(prefix ANY, line int) *BaseCodegenStmt {
	return &BaseCodegenStmt{
		ToolPath:       strStructCodegenTool.any(),
		Prefix:         prefix,
		OutputIncludes: structCodegenOutputIncludes,
		Macro:          tokStructCodegen.str(),
		Line:           line,
	}
}

func scAddInclArgument(args []ANY, start int) (path, scope ANY, end int, ok bool) {
	sc := false

	for i := start; i < len(args); i++ {
		switch args[i] {
		case kwGLOBAL.any(), kwONE_LEVEL.any():
			scope = args[i]
		case kwLOCAL.any():
		case kwFOR.any():
			if i+1 >= len(args) || args[i+1] != strSc.any() {
				return 0, 0, start, false
			}

			sc = true
			i++
		default:
			if sc {
				return args[i], scope, i, true
			}

			return 0, 0, start, false
		}
	}

	return 0, 0, start, false
}

// LOCAL is the default scope of ADDINCL and its argument loop skips the keyword without
// touching the scope it holds for the next directory (TModuleBuilder, the NMacro::ADDINCL
// branch of devtools/ymake/module_builder.cpp), so ADDINCL(GLOBAL LOCAL dir) is global.
func dropAddInclLocal(args []ANY) []ANY {
	first := slices.Index(args, kwLOCAL.any())

	if first < 0 {
		return args
	}

	out := append(make([]ANY, 0, len(args)), args[:first]...)

	for i, arg := range args[first:] {
		if arg != kwLOCAL.any() || i+first > 0 && args[i+first-1] == kwFOR.any() {
			out = append(out, arg)
		}
	}

	return out
}

func splitAddInclPaths(args []ANY) *AddInclStmt {
	args = dropAddInclLocal(args)

	var globalPaths, oneLevelPaths, ownPaths, cythonPaths, cythonGlobalPaths, asmPaths, protoPaths, protoGlobalPaths, protoAllPaths, flatcPaths, flatcGlobalPaths, swigPaths, swigGlobalPaths, scPaths, scGlobalPaths, scExportPaths, userGlobalPaths, allPaths []ANY

	for i := 0; i < len(args); i++ {
		if path, scope, end, ok := scAddInclArgument(args, i); ok {
			scPaths = append(scPaths, path)

			switch scope {
			case kwGLOBAL.any():
				scGlobalPaths = append(scGlobalPaths, path)
				scExportPaths = append(scExportPaths, path)
			case kwONE_LEVEL.any():
				scExportPaths = append(scExportPaths, path)
			}

			i = end

			continue
		}

		if args[i] == kwONE_LEVEL.any() {
			i++

			if i < len(args) {
				oneLevelPaths = append(oneLevelPaths, args[i])
				ownPaths = append(ownPaths, args[i])
				userGlobalPaths = append(userGlobalPaths, args[i])
				allPaths = append(allPaths, args[i])
			}

			continue
		}

		if args[i] == kwFOR.any() {
			if i+2 < len(args) && args[i+1] == strProto2.any() {
				protoPaths = append(protoPaths, args[i+2])
				protoAllPaths = append(protoAllPaths, args[i+2])
				i += 2

				continue
			}

			if i+2 < len(args) && args[i+1] == strFlatc.any() {
				flatcPaths = append(flatcPaths, args[i+2])
				i += 2

				continue
			}

			if i+2 < len(args) && args[i+1] == strCython.any() {
				cythonPaths = append(cythonPaths, args[i+2])
				i += 2

				continue
			}

			if i+2 < len(args) && args[i+1] == strAsm.any() {
				asmPaths = append(asmPaths, args[i+2])
				i += 2

				continue
			}

			if i+2 < len(args) && args[i+1] == strSwig.any() {
				swigPaths = append(swigPaths, args[i+2])
				i += 2

				continue
			}

			if i+1 < len(args) && args[i+1] == strC6.any() {
				i++

				continue
			}

			i += 2

			continue
		}

		if args[i] == kwGLOBAL.any() {
			i++

			if i < len(args) && args[i] == kwFOR.any() {
				if i+2 < len(args) && args[i+1] == strFlatc.any() {
					flatcPaths = append(flatcPaths, args[i+2])
					flatcGlobalPaths = append(flatcGlobalPaths, args[i+2])
					i += 2

					continue
				}

				if i+2 < len(args) && args[i+1] == strCython.any() {
					cythonPaths = append(cythonPaths, args[i+2])
					cythonGlobalPaths = append(cythonGlobalPaths, args[i+2])
					i += 2

					continue
				}

				if i+2 < len(args) && args[i+1] == strAsm.any() {
					asmPaths = append(asmPaths, args[i+2])
					i += 2

					continue
				}

				if i+2 < len(args) && args[i+1] == strProto2.any() {
					protoGlobalPaths = append(protoGlobalPaths, args[i+2])
					protoAllPaths = append(protoAllPaths, args[i+2])
					i += 2

					continue
				}

				if i+2 < len(args) && args[i+1] == strSwig.any() {
					swigPaths = append(swigPaths, args[i+2])
					swigGlobalPaths = append(swigGlobalPaths, args[i+2])
					i += 2

					continue
				}

				if i+1 < len(args) && args[i+1] != strC6.any() {
					i += 2

					continue
				}

				i++
				i++
			}

			if i < len(args) {
				globalPaths = append(globalPaths, args[i])
				userGlobalPaths = append(userGlobalPaths, args[i])
				allPaths = append(allPaths, args[i])
			}
		} else {
			ownPaths = append(ownPaths, args[i])
			allPaths = append(allPaths, args[i])
		}
	}

	return &AddInclStmt{
		GlobalPaths:       astArgs.list(globalPaths...),
		OneLevelPaths:     astArgs.list(oneLevelPaths...),
		OwnPaths:          astArgs.list(ownPaths...),
		CythonPaths:       astArgs.list(cythonPaths...),
		CythonGlobalPaths: astArgs.list(cythonGlobalPaths...),
		AsmPaths:          astArgs.list(asmPaths...),
		ProtoPaths:        astArgs.list(protoPaths...),
		ProtoGlobalPaths:  astArgs.list(protoGlobalPaths...),
		ProtoAllPaths:     astArgs.list(protoAllPaths...),
		FlatcPaths:        astArgs.list(flatcPaths...),
		FlatcGlobalPaths:  astArgs.list(flatcGlobalPaths...),
		SwigPaths:         astArgs.list(swigPaths...),
		SwigGlobalPaths:   astArgs.list(swigGlobalPaths...),
		ScPaths:           astArgs.list(scPaths...),
		ScGlobalPaths:     astArgs.list(scGlobalPaths...),
		ScExportPaths:     astArgs.list(scExportPaths...),
		UserGlobalPaths:   astArgs.list(userGlobalPaths...),
		AllPaths:          astArgs.list(allPaths...),
		diag:              diagnoseAddIncl(args),
	}
}

func (p *Parser) parseIf(ifTok Token) *IfStmt {
	cond := p.compileIfCond(p.parseMacroArgs(ifTok))
	thenBody, endTok := p.parseStmts(termIfBody)
	node := astOne(astIfs, IfStmt{Cond: cond, Then: thenBody, Line: ifTok.line})

	if endTok.kind == tokEOF {
		return node
	}

	switch endTok.id {
	case kwENDIF:
		p.consumeEmptyMacroArgs(endTok)

		return node
	case kwELSE:
		p.consumeEmptyMacroArgs(endTok)

		elseBody, endIf := p.parseStmts(termIfBody)

		node.Else = elseBody

		if endIf.kind == tokEOF {
			return node
		}

		if endIf.id != kwENDIF {
			p.lex.throwParse(endIf.line, endIf.col, "expected ENDIF after ELSE block, got %s", endIf.string())
		}

		p.consumeEmptyMacroArgs(endIf)

		return node
	}

	nested := p.parseIf(endTok)

	node.Else = astStmts.list(nested)

	return node
}

func (p *Parser) readCondTokens(ifTok Token) []Token {
	lp := p.lex.next()

	if lp.kind != tokLParen {
		p.lex.throwParse(lp.line, lp.col, "expected '(' after IF, got %s", describeToken(lp))
	}

	out := p.condTokBuf[:0]
	depth := 1

	for {
		tok := p.lex.next()

		switch tok.kind {
		case tokEOF:
			p.lex.throwParse(ifTok.line, ifTok.col, "unterminated IF condition (missing ')')")
		case tokLParen:
			depth++
			out = append(out, tok)
		case tokRParen:
			depth--

			if depth == 0 {
				p.condTokBuf = out

				return out
			}

			out = append(out, tok)
		case tokIdent, tokWord, tokString, tokInt, tokEq, tokLt, tokLe, tokNotEq, tokGe, tokGt:
			out = append(out, tok)
		}
	}
}

func (p *Parser) consumeEmptyMacroArgs(kwTok Token) {
	p.parseMacroArgs(kwTok)
}

type CondParser struct {
	toks   []Token
	pos    int
	parent *Parser
	ifTok  Token
}

type IfCondCompiler struct {
	args  []ANY
	pos   int
	nodes []CondNode
}

func (p *Parser) compileIfCond(args []ANY) []CondNode {
	if len(args) == 0 {
		return condFalse
	}

	c := IfCondCompiler{args: args, nodes: p.condScratch[:0]}

	exc := try(func() {
		if len(args) == 1 {
			c.varExpr(c.take())

			return
		}

		c.orExpr()
	})

	p.condScratch = c.nodes

	if exc != nil {
		return condFalse
	}

	return astConds.list(c.nodes...)
}

func (c *IfCondCompiler) emit(n CondNode) int32 {
	c.nodes = append(c.nodes, n)

	return int32(len(c.nodes) - 1)
}

func (c *IfCondCompiler) at(word STR) bool {
	return c.pos < len(c.args) && c.args[c.pos].str() == word
}

func (c *IfCondCompiler) take() STR {
	if c.pos == len(c.args) {
		throwFmt("macros: incomplete IF condition")
	}

	word := c.args[c.pos].str()

	c.pos++

	return word
}

func (c *IfCondCompiler) orExpr() int32 {
	left := c.andExpr()

	if c.pos == len(c.args) {
		return left
	}

	if !c.at(kwOR) {
		throwFmt("macros: expected OR in IF condition, got %q", c.args[c.pos].string())
	}

	c.pos++

	return c.emit(CondNode{Kind: ckOr, L: left, R: c.orExpr()})
}

func (c *IfCondCompiler) andExpr() int32 {
	left := c.notExpr()

	if !c.at(kwAND) {
		return left
	}

	c.pos++

	return c.emit(CondNode{Kind: ckAnd, L: left, R: c.andExpr()})
}

func (c *IfCondCompiler) notExpr() int32 {
	if !c.at(kwNOT) {
		return c.binaryExpr()
	}

	c.pos++

	return c.emit(CondNode{Kind: ckNot, L: c.notExpr()})
}

func (c *IfCondCompiler) binaryExpr() int32 {
	left := c.unaryExpr()

	if c.pos == len(c.args) || c.at(kwAND) || c.at(kwOR) {
		return left
	}

	op := c.take().string()
	right := c.emit(CondNode{Kind: ckString, Name: c.take().string()})

	switch op {
	case "==":
		return c.emit(CondNode{Kind: ckEq, L: left, R: right})
	case "!=":
		return c.emit(CondNode{Kind: ckNot, L: c.emit(CondNode{Kind: ckEq, L: left, R: right})})
	case "MATCHES":
		return c.emit(CondNode{Kind: ckMatches, L: left, R: right})
	case "STARTS_WITH":
		return c.emit(CondNode{Kind: ckStartsWith, L: left, R: right})
	case "ENDS_WITH":
		return c.emit(CondNode{Kind: ckEndsWith, L: left, R: right})
	case "VERSION_GT", "VERSION_GE", "VERSION_LT", "VERSION_LE":
		return c.emit(CondNode{Kind: ckVersionCmp, Name: op, L: left, R: right})
	case ">":
		return c.emit(CondNode{Kind: ckGt, L: left, R: right})
	case "<":
		return c.emit(CondNode{Kind: ckLt, L: left, R: right})
	case ">=":
		return c.emit(CondNode{Kind: ckNot, L: c.emit(CondNode{Kind: ckLt, L: left, R: right})})
	case "<=":
		return c.emit(CondNode{Kind: ckNot, L: c.emit(CondNode{Kind: ckGt, L: left, R: right})})
	}

	return c.emit(CondNode{Kind: ckUnsupportedOp, Name: op, L: left, R: right})
}

func (c *IfCondCompiler) unaryExpr() int32 {
	switch word := c.take(); word {
	case kwDEFINED:
		name := c.take()

		return c.emit(CondNode{Kind: ckDefined, Name: name.string(), Env: internEnvSTR(name)})
	case kwISNUM:
		name := c.take()

		return c.emit(CondNode{Kind: ckIsNum, Name: name.string(), Env: internEnvSTR(name)})
	default:
		return c.varExpr(word)
	}
}

func (c *IfCondCompiler) varExpr(word STR) int32 {
	if name := word.string(); strings.HasPrefix(name, "$") {
		return c.emit(CondNode{Kind: ckString, Name: name})
	}

	return c.emit(CondNode{Kind: ckIdent, Name: word.string(), Env: internEnvSTR(word)})
}

func (c *CondParser) emit(n CondNode) int32 {
	c.parent.condScratch = append(c.parent.condScratch, n)

	return int32(len(c.parent.condScratch) - 1)
}

func (c *CondParser) peek() (Token, bool) {
	if c.pos >= len(c.toks) {
		return Token{}, false
	}

	return c.toks[c.pos], true
}

func (c *CondParser) consume() Token {
	t := c.toks[c.pos]

	c.pos++

	return t
}

func (c *CondParser) parseOr() int32 {
	left := c.parseAnd()

	for {
		t, ok := c.peek()

		if !ok || !(t.kind == tokIdent && t.id == kwOR) {
			return left
		}

		c.consume()

		right := c.parseAnd()

		left = c.emit(CondNode{Kind: ckOr, L: left, R: right})
	}
}

func (c *CondParser) parseAnd() int32 {
	left := c.parseNot()

	for {
		t, ok := c.peek()

		if !ok || !(t.kind == tokIdent && t.id == kwAND) {
			return left
		}

		c.consume()

		right := c.parseNot()

		left = c.emit(CondNode{Kind: ckAnd, L: left, R: right})
	}
}

func (c *CondParser) parseNot() int32 {
	t, ok := c.peek()

	if ok && t.kind == tokIdent && t.id == kwNOT {
		c.consume()

		return c.emit(CondNode{Kind: ckNot, L: c.parseNot()})
	}

	return c.parseCmp()
}

func (c *CondParser) parseCmp() int32 {
	left := c.parseAtom()
	t, ok := c.peek()

	if !ok {
		return left
	}

	switch t.kind {
	case tokEq:
		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		return c.emit(CondNode{Kind: ckEq, L: left, R: right})
	case tokLt:
		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		return c.emit(CondNode{Kind: ckLt, L: left, R: right})
	case tokNotEq:

		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		eq := c.emit(CondNode{Kind: ckEq, L: left, R: right})

		return c.emit(CondNode{Kind: ckNot, L: eq})
	case tokGt:

		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		return c.emit(CondNode{Kind: ckGt, L: left, R: right})
	case tokLe:
		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		lt := c.emit(CondNode{Kind: ckGt, L: left, R: right})

		return c.emit(CondNode{Kind: ckNot, L: lt})
	case tokGe:

		c.consume()

		right := c.parseAtom()

		c.rejectChainedCmp(t)

		lt := c.emit(CondNode{Kind: ckLt, L: left, R: right})

		return c.emit(CondNode{Kind: ckNot, L: lt})
	}

	return left
}

func (c *CondParser) rejectChainedCmp(prev Token) {
	t, ok := c.peek()

	if !ok {
		return
	}

	if t.kind == tokEq || t.kind == tokLt || t.kind == tokLe || t.kind == tokNotEq || t.kind == tokGe || t.kind == tokGt {
		c.parent.lex.throwParse(t.line, t.col, "chained comparison %s after %s is not supported", describeToken(t), describeToken(prev))
	}
}

func (c *CondParser) parseAtom() int32 {
	t, ok := c.peek()

	if !ok {
		c.parent.lex.throwParse(c.ifTok.line, c.ifTok.col, "unexpected end of IF condition")
	}

	if t.kind == tokLParen {
		c.consume()

		inner := c.parseOr()
		closer, hasCloser := c.peek()

		if !hasCloser || closer.kind != tokRParen {
			c.parent.lex.throwParse(t.line, t.col, "missing ')' in IF condition")
		}

		c.consume()

		return inner
	}

	if t.kind == tokString {
		c.consume()

		return c.emit(CondNode{Kind: ckString, Name: t.string()})
	}

	if t.kind == tokInt {
		c.consume()

		n := 0
		value := t.string()

		for i := 0; i < len(value); i++ {
			n = n*10 + int(value[i]-'0')
		}

		return c.emit(CondNode{Kind: ckInt, Name: value, Ival: n})
	}

	value := t.string()

	if t.kind == tokIdent || (t.kind == tokWord && isIdentShapedName(value)) {
		c.consume()

		return c.emit(CondNode{Kind: ckIdent, Name: value, Env: internEnvSTR(t.id)})
	}

	if t.kind == tokWord {
		c.consume()

		return c.emit(CondNode{Kind: ckString, Name: value})
	}

	c.parent.lex.throwParse(t.line, t.col, "unexpected %s in IF condition", describeToken(t))

	return -1
}

func (p *Parser) expandInclude(nameTok Token) {
	args := p.parseMacroArgs(nameTok)

	if len(args) == 0 {
		p.lex.throwParse(nameTok.line, nameTok.col, "INCLUDE expects at least 1 argument (the path)")
	}

	p.expandOneInclude(nameTok, args[0].string())
}

func (p *Parser) expandOneInclude(nameTok Token, rel string) {
	if strings.ContainsRune(strings.TrimPrefix(rel, "${ARCADIA_ROOT}/"), '$') {
		includeStmtCount++
		p.stmtScratch = append(p.stmtScratch, &IncludeStmt{File: p.name, Path: rel, Line: nameTok.line, id: includeStmtCount})

		return
	}

	var target string

	if suffix, ok := strings.CutPrefix(rel, "${ARCADIA_ROOT}/"); ok {
		target = cleanRel(suffix)
	} else if filepath.IsAbs(rel) {
		p.lex.throwParse(nameTok.line, nameTok.col, "INCLUDE(%s): absolute paths escape the source root", rel)
	} else {
		target = cleanRel(joinRel(pathDir(p.name), rel))
	}

	targetID := internStr(target)

	if seen, _ := p.includes.once.get(uint64(targetID.strID())); seen {
		p.includes.note(targetID, includeSeen)

		return
	}

	p.includes.note(targetID, includeUnseen)

	chain := append(p.includeStack, p.name)

	for _, visited := range chain {
		if visited == target {
			chainStr := ""

			for i, v := range chain {
				if i > 0 {
					chainStr += " -> "
				}

				chainStr += v
			}

			chainStr += " -> " + target

			newException(&ParseError{File: p.name, Line: nameTok.line, Col: nameTok.col, Message: "INCLUDE cycle: " + chainStr, IncludeLoop: append(slices.Clone(chain), target)}).throw()
		}
	}

	for _, m := range p.includes.memos.byTarget[targetID] {
		if p.includes.replay(m) {
			p.stmtScratch = append(p.stmtScratch, m.stmts...)

			return
		}
	}

	if present, _ := p.fs.exists(srcRootRel, target); !present {
		p.stmtScratch = append(p.stmtScratch, &MissingIncludeStmt{File: p.name, Path: target, Line: nameTok.line})

		return
	}

	src := p.fs.openMakefile(targetID)

	defer p.fs.closeMakefile(&src)

	start := len(p.includes.events)
	included := parseInternalWithState(p.fs, targetID, &src, chain, p.includes)

	p.includes.memos.byTarget[targetID] = append(p.includes.memos.byTarget[targetID], &includeMemo{stmts: included.Stmts, events: slices.Clone(p.includes.events[start:])})
	p.stmtScratch = append(p.stmtScratch, included.Stmts...)
}

func describeToken(t Token) string {
	switch t.kind {
	case tokEOF:
		return "end of file"
	case tokIdent:
		return fmt.Sprintf("identifier %q", t.string())
	case tokString:
		return fmt.Sprintf("string %q", t.string())
	case tokWord:
		return fmt.Sprintf("word %q", t.string())
	case tokLParen:
		return "'('"
	case tokRParen:
		return "')'"
	case tokInt:
		return fmt.Sprintf("integer %s", t.string())
	case tokEq:
		return "'=='"
	case tokLt:
		return "'<'"
	case tokLe:
		return "'<='"
	case tokNotEq:
		return "'!='"
	case tokGe:
		return "'>='"
	}

	return "'>'"
}

func (*ModuleStmt) stmtMarker() {
}

func (*DeclareResourceStmt) stmtMarker() {
}

func (*MacroGuardStmt) stmtMarker() {
}

func (*PeerdirStmt) stmtMarker() {
}

func (*SrcsStmt) stmtMarker() {
}

func (*SetStmt) stmtMarker() {
}

func (*EndStmt) stmtMarker() {
}

func (*UnknownStmt) stmtMarker() {
}

func (*IfStmt) stmtMarker() {
}

func (*JoinSrcsStmt) stmtMarker() {
}

func (*AddInclStmt) stmtMarker() {
}

func (*CFlagsStmt) stmtMarker() {
}

func (*CXXFlagsStmt) stmtMarker() {
}

func (*CONLYFlagsStmt) stmtMarker() {
}

func (*LDFlagsStmt) stmtMarker() {
}

func (*SrcDirStmt) stmtMarker() {
}

func (*GlobalSrcsStmt) stmtMarker() {
}

func (*GenerateEnumSerializationStmt) stmtMarker() {
}

func (*DefaultVarStmt) stmtMarker() {
}

func (*RunProgramStmt) stmtMarker() {
}

func (*RunPythonStmt) stmtMarker() {
}

func (*FromSandboxStmt) stmtMarker() {
}

func (*SplitCodegenStmt) stmtMarker() {
}

func (*BaseCodegenStmt) stmtMarker() {
}

func (*ConfigureFileStmt) stmtMarker() {
}

func (*CreateBuildInfoStmt) stmtMarker() {
}

func (*RunAntlr4CppStmt) stmtMarker() {
}

func (*RunAntlr4CppSplitStmt) stmtMarker() {
}

func (*RunAntlrStmt) stmtMarker() {
}

func (*ResourceStmt) stmtMarker() {
}

func (*ResourceFilesStmt) stmtMarker() {
}

func (*AllResourceFilesStmt) stmtMarker() {
}

func (*MissingIncludeStmt) stmtMarker() {
}

func (*ConfigureErrorStmt) stmtMarker() {
}

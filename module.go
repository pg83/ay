package main

var (
	PlatformDefaultLinuxAArch64 = makePlatformID(OSLinux, ISAAArch64)
	PlatformDefaultLinuxX8664   = makePlatformID(OSLinux, ISAX8664)
)

const (
	OSLinux    OS  = "linux"
	OSDarwin   OS  = "darwin"
	ISAX8664   ISA = "x86_64"
	ISAAArch64 ISA = "aarch64"
	ISAArm64   ISA = "arm64"
	ISAI386    ISA = "i386"
	ISAI686    ISA = "i686"
)

const (
	LangNone Language = iota
	LangCPP
	LangProto
	LangGo
	LangPy
	LangJava

	LangDescProto
	LangTSPrepare
	LangTS
	LangDocsProto
	LangRosBindings
	LangPackage
	LangPy2
	LangProtoDescriptions
	LangFbsJavaNative
	LangRustHost
)

const (
	KindBin ModuleKind = iota
	KindLib
)

const (
	demandNone ModuleDemand = iota
	demandSelf
	demandLinked
)

type Language int

type ModuleKind int

type OS string

type ISA string

type PlatformID string

func makePlatformID(os OS, isa ISA) PlatformID {
	return PlatformID("default-" + string(os) + "-" + string(isa))
}

type FlagSet struct {
	NoLibc             bool
	NoUtil             bool
	NoRuntime          bool
	NoPlatform         bool
	NoCompilerWarnings bool
	NoWShadow          bool
	NoExportDynSymbols bool
	IsCpp              bool
}

type ModuleDemand uint8

type ModuleInstance struct {
	Path              VFS
	PeerFrom          VFS
	Kind              ModuleKind
	Language          Language
	Platform          *Platform
	PeerTags          STR
	configuredVariant uint16 // One-based position in the multimodule's configured variant order.
	Peer              PeerRequest
	Demand            ModuleDemand
	YqlCurrent        bool
}

func newToolInstance(host *Platform, path string) ModuleInstance {
	return ModuleInstance{
		Path:     source(path),
		Kind:     KindBin,
		Demand:   demandLinked,
		Language: LangCPP,
		Platform: host,
	}
}

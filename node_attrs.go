package main

import (
	"slices"
	"strconv"
	"strings"
	"unsafe"
)

var (
	envVarsVCS       = EnvVars{{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()}}
	envVarsVCSYasm   = EnvVars{{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()}, {Name: envYASM_TEST_SUITE, Value: strOne.any()}}
	envVarsVCSPyHash = EnvVars{{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()}, {Name: envPYTHONHASHSEED, Value: strZero.any()}}
	envVarsVCSCuda   = EnvVars{{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()}, {Name: cudaPathEnv, Value: cudaPathValueStr.any()}}
)

var procKindStr = [...]string{
	pkPI:  "PI",
	pkRC:  "RC",
	pkTT:  "TT",
	pkBP:  "BP",
	pkPO:  "PO",
	pkFBS: "FBS",
	pkSS:  "SS",
	pkPC:  "PC",
	pkUD:  "UD",
	pkML:  "ML",
	pkGL:  "GL",
	pkPK:  "PK",
	pkRS:  "RS",
	pkIM:  "IM",
	pkSM:  "SM",
	pkCI:  "CI",
	pkFA:  "FA",
	pkER:  "ER",
	pkIL:  "IL",
	pkTR:  "TR", pkDL: "DL",
	pkCL: "CL",
	pkLC: "LC",
	pkUG: "UG", pkRP: "RP",
	pkTSProto: "TS_PRO",
	pkNone:    "", pkAS: "AS", pkAR: "AR", pkBI: "BI", pkBC: "BC", pkCC: "CC",
	pkCF: "CF", pkCH: "CH", pkCP: "CP", pkCY: "CY", pkEN: "EN", pkEV: "EV",
	pkFP: "FP", pkP3: "P3", pkP2: "P2", pkFETCH: "FT", pkFG: "FG", pkFL: "FL", pkFL64: "FL64", pkFJ: "FJ", pkFM: "FM", pkGP: "GP", pkGZ: "GZ", pkHT: "HT", pkJS: "JS", pkJV: "JV", pkLD: "LD", pkGO: "GO", pkGoTool: "go", pkLX: "LX", pkLJ: "LJ", pkLU: "LU", pkMN: "MN", pkOP: "OP",
	pkPB: "PB", pkPR: "PR", pkPY: "PY", pkR5: "R5", pkR6: "R6", pkRD: "RD",
	pkSB:   "SB",
	pkSF:   "SF",
	pkSTUB: "STUB", pkSW: "SW", pkTEST: "TEST", pkTEST2: "TEST2", pkTS: "TS", pkYC: "YC", pkGR: "GR", pkGM: "GM", pkGS: "GS", pkGC: "GC",
	pkld: "ld", pkDX: "DX", pkBN: "BN", pkSV: "SV", pkSC: "SC", pkPD: "PD", pkCU: "CU", pkTSDep: "TS_DEP", pkTSLib: "TS_LIB", pkTSPkg: "TS_PKG", pkTSTest: "TS_TST", pkTSJest: "TS_JST", pkUN: "UN", pkUT: "UT", pkDO: "DO", pkUJ: "UJ",
	pkFS: "FS", pkIJ: "IJ", pkJP: "JP", pkJT: "JT", pkRJ: "RJ", pkTM: "TM", pkTA: "TA", pkTL: "TL", pkNots: "NOTS",
}

var pColorStr = [...]string{
	pcRed:  "red",
	pcCyan: "cyan",
	pcNone: "", pcGreen: "green", pcLightBlue: "light-blue", pcLightCyan: "light-cyan",
	pcLightGreen: "light-green", pcLightRed: "light-red", pcMagenta: "magenta", pcYellow: "yellow", pcBlue: "blue",
}

var networkModeStr = [...]string{
	nwNone: "", nwRestricted: "restricted", nwFull: "full",
}

const (
	nwNone NetworkMode = iota
	nwRestricted
	nwFull
)

const (
	pkNone ProcKind = iota
	pkRC
	pkTT
	pkPI
	pkSS
	pkPC
	pkML
	pkGL
	pkPK
	pkRS
	pkIM
	pkSM
	pkFA
	pkCI
	pkAS
	pkAR
	pkBI
	pkBC
	pkBP
	pkCC
	pkCL
	pkCF
	pkCH
	pkCP
	pkCY
	pkEN
	pkEV
	pkFP
	pkP3
	pkFETCH
	pkFG
	pkFL
	pkFL64
	pkFJ
	pkFM
	pkGP
	pkGZ
	pkHT
	pkJS
	pkJV
	pkLD
	pkLC
	pkGO
	pkGoTool
	pkLX
	pkLJ
	pkLU
	pkMN
	pkOP
	pkPB
	pkPR
	pkPY
	pkR5
	pkR6
	pkRD
	pkSB
	pkSF
	pkSTUB
	pkSW
	pkTEST
	pkTEST2
	pkTS
	pkYC
	pkGR
	pkGM
	pkGS
	pkGC
	pkld
	pkDX
	pkBN
	pkSV
	pkSC
	pkPD
	pkCU
	pkTSDep
	pkTSLib
	pkTSPkg
	pkTSTest
	pkTSJest
	pkUN
	pkUT
	pkTSProto
	pkDO
	pkUJ
	pkFS
	pkIJ
	pkJP
	pkJT
	pkRJ
	pkTM
	pkTA
	pkDL
	pkTR
	pkTL
	pkFBS
	pkIL
	pkUG
	pkRP
	pkUD
	pkPO
	pkP2
	pkNots
	pkER
)

const (
	pcNone PColor = iota
	pcRed
	pcCyan
	pcGreen
	pcLightBlue
	pcLightCyan
	pcLightGreen
	pcLightRed
	pcMagenta
	pcYellow
	pcBlue
)

type EnvVar struct {
	Name  ENV
	Value ANY
}

// Runtime-only assignments follow the entries used for the cache UID.
// The flag fits in the interned name without widening every environment entry.
const envRuntimeOnly ENV = 1 << 31

func (e EnvVar) name() ENV {
	return e.Name &^ envRuntimeOnly
}

type EnvVars []EnvVar

func (env EnvVars) withUID() EnvVars {
	for len(env) != 0 && env[len(env)-1].Name&envRuntimeOnly != 0 {
		env = env[:len(env)-1]
	}

	return env
}

func (c *jsonWriteCache) appendEnv(buf []byte, env EnvVars) []byte {
	if len(env) == 0 {
		return append(buf, '{', '}')
	}

	key := jsonSliceKey{unsafe.Pointer(&env[0]), len(env)}

	if next, ok := c.cached(buf, key); ok {
		return next
	}

	start := len(buf)

	buf = append(buf, '{')
	uidCount := len(env.withUID())
	runtime := env[uidCount:]

	for i, e := range env {
		if len(runtime) != 0 && i < uidCount && slices.ContainsFunc(runtime, func(other EnvVar) bool {
			return e.Name == other.name()
		}) {
			continue
		}
		if len(buf) > start+1 {
			buf = append(buf, ',')
		}

		buf = appendString(buf, e.name().string())
		buf = append(buf, ':')

		if v := e.Value.vfs(); v != 0 {
			buf = appendVFS(buf, v)
		} else {
			buf = appendString(buf, e.Value.string())
		}
	}

	buf = append(buf, '}')
	c.remember(key, buf[start:])

	return buf
}

type NetworkMode uint8

func (m NetworkMode) string() string {
	return networkModeStr[m]
}

type Requirements struct {
	CPU             float64
	RAM             float64
	RAMText         string
	KVM             bool
	DNS             string
	Network         NetworkMode
	RAMDisk         float64
	HasRAMDisk      bool
	TestOutputLimit uint64
	SbVault         string
	Yav             string
}

type ProcKind uint8

func (k ProcKind) string() string {
	return procKindStr[k]
}

type PColor uint8

func (c PColor) string() string {
	return pColorStr[c]
}

type KV struct {
	P                ProcKind
	PC               PColor
	ShowOut          bool
	ShowOutBool      bool
	Soe              bool
	Name             string
	DisableCache     bool
	SpecialRunner    string
	HasSpecialRunner bool
	RunTestNode      bool
	LDTestNode       bool
}

type KVExt struct {
	Key string
	Val string
}

func sortedKVExts(exts []KVExt) []KVExt {
	if len(exts) < 2 {
		return exts
	}

	out := append([]KVExt(nil), exts...)

	slices.SortFunc(out, func(a, b KVExt) int { return strings.Compare(a.Key, b.Key) })

	return out
}

type JsonObj struct {
	buf []byte
	n   int
}

func (o *JsonObj) sep() {
	if o.n > 0 {
		o.buf = append(o.buf, ',')
	}

	o.n++
}

func (o *JsonObj) str(key, val string) {
	if val == "" {
		return
	}

	o.forceStr(key, val)
}

func (o *JsonObj) forceStr(key, val string) {
	o.sep()
	o.buf = appendString(o.buf, key)
	o.buf = append(o.buf, ':')
	o.buf = appendString(o.buf, val)
}

func (o *JsonObj) boolTrue(key string, v bool) {
	if !v {
		return
	}

	o.sep()
	o.buf = appendString(o.buf, key)
	o.buf = append(o.buf, ':', 't', 'r', 'u', 'e')
}

func (o *JsonObj) num(key string, v float64) {
	o.sep()
	o.buf = appendString(o.buf, key)
	o.buf = append(o.buf, ':')
	o.buf = strconv.AppendFloat(o.buf, v, 'f', -1, 64)
}

func appendRequirements(buf []byte, r *Requirements) []byte {
	if r == nil {
		return append(buf, `{"cpu":1,"network":"restricted","ram":32}`...)
	}

	o := JsonObj{buf: append(buf, '{')}

	if r.CPU != 0 {
		o.num("cpu", r.CPU)
	}

	o.str("dns", r.DNS)
	o.boolTrue("kvm", r.KVM)
	o.str("network", r.Network.string())

	if r.RAM != 0 {
		o.num("ram", r.RAM)
	} else if r.RAMText != "" {
		o.str("ram", r.RAMText)
	}

	if r.HasRAMDisk {
		o.num("ram_disk", r.RAMDisk)
	}

	if r.SbVault != "" {
		o.str("sb_vault", r.SbVault)
	}

	if r.TestOutputLimit != 0 {
		o.num("test_output_limit", float64(r.TestOutputLimit))
	}

	if r.Yav != "" {
		o.str("yav", r.Yav)
	}

	return append(o.buf, '}')
}

func appendKV(buf []byte, kv KV, extra *NodeExtra) []byte {
	o := JsonObj{buf: append(buf, '{')}

	var exts []KVExt

	path, splitFile := "", ""

	if extra != nil {
		exts, path = extra.KVExts, extra.KVPath

		if extra.SplitFile != 0 {
			splitFile = extra.SplitFile.string()
		}
	}

	if kv.DisableCache {
		o.forceStr("disable_cache", "yes")
	}

	for _, e := range sortedKVExts(exts) {
		o.forceStr(e.Key, e.Val)
	}

	if kv.LDTestNode {
		o.forceStr("ld_test_node", "1")
	}

	o.str("name", kv.Name)
	o.str("p", kv.P.string())
	o.str("path", path)
	o.str("pc", kv.PC.string())
	o.boolTrue("run_test_node", kv.RunTestNode)

	if kv.ShowOut {
		o.forceStr("show_out", "yes")
	} else {
		o.boolTrue("show_out", kv.ShowOutBool)
	}

	if kv.Soe {
		o.forceStr("soe", "yes")
	}

	if kv.HasSpecialRunner {
		o.forceStr("special_runner", kv.SpecialRunner)
	}

	o.str("split_file", splitFile)

	if extra != nil && extra.HasSplitIndex {
		o.num("split_index", float64(extra.SplitIndex))
	}

	return append(o.buf, '}')
}

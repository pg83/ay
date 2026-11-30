package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var dataValidationResourceID = regexp.MustCompile(`^sbr:/?/?([0-9]+)=?.*`)

const maxCorpusResourcesAllowed = 5

func resourceValidationEnabled(env Environment) bool {
	return !env.is(envValidateData, strNo) && !env.is(envCppAnalysisMode, strYes)
}

func (ctx *GenCtx) dataValidationSuite(project STR, data, env []string, globals []ResourceDecl, uidExt string) *TestSuite {
	var ids []STR

	for _, entry := range data {
		if match := dataValidationResourceID.FindStringSubmatch(entry); match != nil {
			ids = append(ids, internStr(match[1]))
		}
	}

	return ctx.resourceValidationSuite(project, "validate_data_sbr", ids, env, globals, uidExt)
}

func (ctx *GenCtx) sandboxValidationSuite(project STR, fromSandboxes []*FromSandboxStmt, env []string, globals []ResourceDecl, uidExt string) *TestSuite {
	ids := make([]STR, len(fromSandboxes))

	for i, stmt := range fromSandboxes {
		ids[i] = stmt.ResourceId.textSTR()
	}

	return ctx.resourceValidationSuite(project, "validate_resource", ids, env, globals, uidExt)
}

func (ctx *GenCtx) resourceValidationSuite(project STR, name string, ids []STR, env []string, globals []ResourceDecl, uidExt string) *TestSuite {
	if len(ids) == 0 {
		return nil
	}

	ids = sortedUniqueSTR(ids)

	nameID := internStr(name)
	s := &TestSuite{p: ctx.target, projectPath: project, name: nameID, testType: nameID, ciType: strTest, size: strSmall, timeout: 60, env: env, globals: globals, network: "full", setupPythonpathEnv: true, supportsTestParameters: true, clearEnvironment: true, noRetries: true, runInputs: []VFS{project.source()}, inputNames: ids}

	if uidExt != "" {
		s.uidSalt = "sbr_uid_ext=" + uidExt
	}

	s.runCmd = func(work string, _ TestChunk) []ANY {
		checker := "check_resource"

		if ctx.tests.dist {
			checker += " --verbose"
		}

		if token := os.Getenv("YA_TOKEN"); token != "" {
			checker += " --token " + token
		}

		out := []ANY{testToolHostPathArg, strRunCheck.any(), strSourceRoot2.any(), testSourceRootArg, strChecker.any(), testArg(checker), strCheckName.any(), canonicalANY(s.testType.any()),
			strTracePath.any(), testArg(work + "/ytest.report.trace"), strOutPath.any(), testArg(work + "/testing_out_stuff"), strLogPath.any(), testArg(work + "/testing_out_stuff/run_check.log")}

		for _, id := range s.inputNames {
			out = append(out, canonicalANY(id.any()))
		}

		return append(out, strBatch.any(), strBatchName.any(), testArg(path.Base(project.string())))
	}

	return s
}

func (ctx *GenCtx) fuzzCorpusResources(corpus string) ([]string, int, bool) {
	if path.IsAbs(corpus) {
		data, err := os.ReadFile(corpus)

		if err != nil {
			return nil, 0, true
		}

		return parseFuzzCorpus(data)
	}

	if !ctx.fs.isFile(srcRootRel, corpus) {
		return nil, 0, true
	}

	doc := fact(ctx.fs, fuzzCorpusFact, internStr(corpus))

	if doc.err != "" {
		throwFmt("%s", doc.err)
	}

	return doc.resources, doc.exceeded, doc.ok
}

func parseFuzzCorpus(data []byte) ([]string, int, bool) {
	if !json.Valid(data) {
		return nil, 0, true
	}

	dec := json.NewDecoder(bytes.NewReader(data))

	if throw2(dec.Token()) != json.Delim('{') {
		return nil, 0, false
	}

	var resources []string

	exceeded := 0

	for dec.More() {
		field := throw2(dec.Token()).(string)

		var ids []json.Number

		throw(dec.Decode(&ids))

		if field == "corpus_parts" && len(ids) > 2*maxCorpusResourcesAllowed {
			exceeded = len(ids)
		}

		for n, id := range ids {
			resources = append(resources, strconv.Itoa(throw2(strconv.Atoi(id.String())))+"="+field+"/"+strconv.Itoa(n))
		}
	}

	return resources, exceeded, true
}

func (ctx *GenCtx) emitTestData(uri string) NodeRef {
	id, _, _ := strings.Cut(strings.TrimPrefix(uri, "sbr://"), "=")
	dir := "sandbox-storage/" + id
	out := build(dir + "/resource")
	registry := ctx.scannerForPlatform(ctx.target).codegen

	if info := registry.use(out); info != nil {
		return info.ProducerRef
	}

	args := []string{testToolHostPath, "download", "--storage-root", testBuildRoot, "--id", id, "--log-path", build("res" + id + ".log").string(), "--rename-to", "resource", "--resource-file", "$(RESOURCE_ROOT)/sbr/" + id + "/resource"}

	var outputs []VFS

	if ctx.tests.dirOutputsInNodes {
		tar := build(dir + "/dir_res.tar")

		outputs = append(outputs, tar)
		args = append(args, "--dir-output-tared-path", tar.string())
	}

	outputs = append(outputs, build(dir+"/resource_info.json"), out, build("res"+id+".log"))

	if ctx.tests.dist {
		args = append(args, "--for-dist-build", "--log-level", "DEBUG", "--timeout", "900")
	}

	if token := os.Getenv("YA_TOKEN"); token != "" {
		args = append(args, "--token", token)
	}

	requirements := *ctx.tests.contextReqs

	requirements.Network = nwFull

	ref := ctx.emit.emit(&Node{Platform: testNoPlatform, Env: ctx.tests.commonEnvVars(), Cmds: ctx.na.cmdList(Cmd{CmdArgs: ctx.na.chunkList(testArgs(args)), Cwd: cwdVFS(testBuildRoot).cwd()}), Outputs: ctx.na.vfsList(outputs...), Extra: &NodeExtra{ResourceURIs: []STR{internStr("sbr:" + id)}}, KV: &KV{P: pkDL, PC: pcLightCyan, ShowOutBool: true}, Requirements: &requirements})

	registry.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref})

	return ref
}

func (ctx *GenCtx) emitExternalLocalTestData(rel string) NodeRef {
	out := build("external_local/" + rel)
	registry := ctx.scannerForPlatform(ctx.target).codegen

	if info := registry.use(out); info != nil {
		return info.ProducerRef
	}

	src := source(rel)
	args := []string{testYMakePython3, "$(S)/build/scripts/fs_tools.py", "copy", src.string(), out.string()}
	ref := ctx.emit.emit(&Node{Extra: &NodeExtra{DisableCache: true}, Platform: testNoPlatform, Cmds: ctx.na.cmdList(Cmd{CmdArgs: ctx.na.chunkList(testArgs(args))}), Inputs: ctx.na.inputList(ctx.na.vfsList(src)), Outputs: ctx.na.vfsList(out), KV: &testNodesKV})

	registry.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref})

	return ref
}

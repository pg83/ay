package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
)

var sourcePluginRoots = [...]string{"build/plugins", "build/internal/plugins"}

type sourceImport struct {
	module string
	alias  STR
}

type sourceModule struct {
	name    string
	file    STR
	paths   []string
	globals map[STR]any
	program *sourceProgram
}

type sourceFunctionRef struct {
	module *sourceModule
	index  int
}

type unavailableSourceValue struct{}
type sourceBuiltinValue STR
type sourceMacroDecorator struct{}
type sourceUnitAnnotation struct{}
type sourceStringArrayAnnotation struct{}

type sourceNamespace struct {
	members map[string]any
	exports []string
}

var sourceYmakeNamespace = sourceNamespace{members: map[string]any{
	"macro":                  sourceMacroDecorator{},
	"Unit":                   sourceUnitAnnotation{},
	"report_configure_error": &sourceNativeFunction{call: (*sourceFrame).reportConfigureError},
}}

func (n *sourceNamespace) member(name string) any {
	if value, ok := n.members[name]; ok {
		return value
	}

	return unavailableSourceValue{}
}

func (m *sourceModule) loadProgram(fs *Tree) *sourceProgram {
	if m.program == nil {
		m.program = sourceFact(fs, sourcePluginProgramFact, &fs.sourcePrograms, m.file)
	}

	return m.program
}

func (m *sourceModule) lookup(name STR) any {
	if value, ok := m.globals[name]; ok {
		return value
	}

	switch name.string() {
	case "any", "bool", "dict", "int", "len", "list", "open", "range", "reversed", "sorted", "str", "tuple", "zip":
		return sourceBuiltinValue(name)
	}

	return unavailableSourceValue{}
}

func (m *sourceModule) declaration(op sourceOp) any {
	c := op.children

	switch op.code {
	case sourceConstant:
		return op.operand
	case sourceGlobal:
		return m.lookup(op.operand.(STR))
	case sourceAttribute:
		return sourceMember(m.declaration(c[0]), op.operand.(STR))
	case sourceCall:
		if _, ok := m.declaration(c[0]).(sourceMacroDecorator); ok {
			return sourceMacroDecorator{}
		}
	case sourceArrayType:
		if m.declaration(c[0]) == sourceBuiltinValue(internStr("tuple")) &&
			m.declaration(c[1]) == sourceBuiltinValue(internStr("str")) {
			return sourceStringArrayAnnotation{}
		}
	case sourceTupleOp, sourceListOp:
		values := make([]any, len(c))
		for i, child := range c {
			values[i] = m.declaration(child)
		}

		if op.code == sourceListOp {
			return &sourceList{items: values}
		}

		tuple := sourceTuple(values)

		return &tuple
	}

	return unavailableSourceValue{}
}

type sourceModuleFacts struct {
	steps []sourceOp
	valid bool
}

var sourceModuleFact = newFact("python-plugin-module", 2, nil, readSourceModuleFacts)

func readSourceModuleFacts(r *FactReader, _ string) sourceModuleFacts {
	return sourceModuleFacts{valid: r.int() != 0, steps: readSourceOps(r, r.int())}
}

// One AST reader handles the uncached declarations of a discovery pass.
// The files are inputs to the parser and are never imported by the reader.
type sourceModuleParser struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *json.Decoder
	stderr bytes.Buffer
}

func (p *sourceModuleParser) read(_ string, chunks [][]byte, w *FactWriter) {
	if p.cmd == nil {
		p.cmd = sourceParserCommand("module")
		p.cmd.Stderr = &p.stderr
		p.input = throw2(p.cmd.StdinPipe())
		p.output = json.NewDecoder(throw2(p.cmd.StdoutPipe()))
		throw(p.cmd.Start())
	}

	data := concatChunks(chunks)
	throw2(fmt.Fprintln(p.input, len(data)))
	throw2(p.input.Write(data))

	var result struct {
		Steps []sourceSyntax
		Error string
	}

	throw(p.output.Decode(&result))
	w.flag(result.Error == "")
	writeSourceSyntax(w, result.Steps)
}

func (p *sourceModuleParser) close() {
	if p.input != nil {
		_ = p.input.Close()
		if err := p.cmd.Wait(); err != nil {
			throwFmt("reading Python plugin declarations: %s: %v", bytes.TrimSpace(p.stderr.Bytes()), err)
		}
	}
}

type sourcePluginLoader struct {
	fs        *Tree
	modules   map[string]*sourceModule
	callbacks map[STR]*registeredSourceCallback
	facts     SourceFactMemo[sourceModuleFacts]
	parser    sourceModuleParser
}

func (fs *Tree) sourceCallback(name STR) *registeredSourceCallback {
	if fs.sourceCallbacks == nil {
		loader := sourcePluginLoader{
			fs: fs, modules: make(map[string]*sourceModule), callbacks: make(map[STR]*registeredSourceCallback),
		}
		defer loader.parser.close()

		// Discovery follows the configured root order and the sorted directory
		// view. Import lookup follows the reverse order after sys.path prepends.
		for _, root := range sourcePluginRoots {
			for _, entry := range fs.listdir(internStr(root)).names {
				if entry&1 != 0 {
					continue
				}

				file := STR(entry >> 1).string()
				if stem, ok := strings.CutSuffix(file, ".py"); ok && !strings.ContainsRune("_.~#", rune(file[0])) {
					loader.module(stem)
				}
			}
		}

		fs.sourceCallbacks = loader.callbacks
	}

	return fs.sourceCallbacks[name]
}

func (l *sourcePluginLoader) locate(stem string, paths []string) (STR, []string) {
	// Within a search root a package initializer takes precedence over a file.
	// Namespace package directories matter only when no concrete module wins.
	var namespace []string

	for _, root := range paths {
		candidate := joinRel(root, stem)
		if present, dir := l.fs.existsRel(candidate); present && dir {
			init := joinRel(candidate, "__init__.py")
			if l.fs.isFilePathClean(init) {
				return internStr(init), []string{candidate}
			}

			namespace = append(namespace, candidate)
		}

		if file := candidate + ".py"; l.fs.isFilePathClean(file) {
			return internStr(file), nil
		}
	}

	return 0, namespace
}

func (l *sourcePluginLoader) module(name string) *sourceModule {
	if m, ok := l.modules[name]; ok {
		return m
	}

	if name == "" || name == "ymake" {
		return nil
	}

	stem := name
	roots := [...]string{sourcePluginRoots[1], sourcePluginRoots[0]}
	paths := roots[:]
	var parent *sourceModule

	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		parent = l.module(name[:dot])
		if parent == nil {
			l.modules[name] = nil

			return nil
		}

		// Importing the package may have initialized this submodule already.
		if m, ok := l.modules[name]; ok {
			return m
		}

		stem, paths = name[dot+1:], parent.paths
	}

	file, packagePaths := l.locate(stem, paths)
	if file == 0 && len(packagePaths) == 0 {
		l.modules[name] = nil

		return nil
	}

	m := &sourceModule{name: name, file: file, paths: packagePaths, globals: make(map[STR]any)}
	l.modules[name] = m

	if file != 0 {
		facts := sourceFactWith(l.fs, sourceModuleFact, &l.facts, file, l.parser.read)
		if !facts.valid {
			l.modules[name] = nil

			return nil
		}

		l.load(m, facts.steps)
	}

	if parent != nil {
		parent.globals[internStr(stem)] = m
	}

	return m
}

func (m *sourceModule) absoluteImport(name string, level int) string {
	if level == 0 {
		return name
	}

	parts := strings.Split(m.name, ".")
	if len(m.paths) == 0 {
		parts = parts[:len(parts)-1]
	}

	if level > len(parts) {
		return ""
	}

	parts = parts[:len(parts)-level+1]
	if name != "" {
		parts = append(parts, name)
	}

	return strings.Join(parts, ".")
}

func (l *sourcePluginLoader) imported(name string) any {
	if m := l.module(name); m != nil {
		return m
	}

	if name == "ymake" {
		return &sourceYmakeNamespace
	}
	if namespace := sourceStdlibNamespaces[name]; namespace != nil {
		return namespace
	}

	return unavailableSourceValue{}
}

func (l *sourcePluginLoader) importStar(target *sourceModule, name string) {
	switch owner := l.imported(name).(type) {
	case *sourceModule:
		all, explicit := owner.globals[internStr("__all__")]
		if !explicit {
			for name, value := range owner.globals {
				if !strings.HasPrefix(name.string(), "_") {
					target.globals[name] = value
				}
			}

			return
		}

		exports, ok := sourceSequence(all)
		if !ok {
			return
		}

		// Python processes a package's fromlist before copying its bindings.
		if len(owner.paths) > 0 {
			for _, item := range exports {
				export, ok := item.(string)
				if !ok {
					return
				}

				if _, present := owner.globals[internStr(export)]; !present {
					l.module(name + "." + export)
				}
			}
		}

		for _, item := range exports {
			export, ok := item.(string)
			if !ok {
				return
			}

			key := internStr(export)
			value, present := owner.globals[key]
			if !present {
				return
			}

			target.globals[key] = value
		}
	case *sourceNamespace:
		if owner.exports != nil {
			// An exported but unsupported member still shadows an older binding.
			for _, export := range owner.exports {
				target.globals[internStr(export)] = owner.member(export)
			}
		} else {
			for name, value := range owner.members {
				if !strings.HasPrefix(name, "_") {
					target.globals[internStr(name)] = value
				}
			}
		}
	}
}

func (l *sourcePluginLoader) load(m *sourceModule, steps []sourceOp) {
	for _, step := range steps {
		switch step.code {
		case sourceImportModule:
			ref := step.operand.(sourceImport)
			value := l.imported(ref.module)
			if ref.alias.isEmpty() {
				head, _, dotted := strings.Cut(ref.module, ".")
				ref.alias = internStr(head)
				if dotted {
					value = l.imported(head)
				}
			}

			m.globals[ref.alias] = value
		case sourceImportSymbol:
			ref := step.operand.(sourceImport)
			name := m.absoluteImport(ref.module, step.slot)
			owner := l.imported(name)
			value := sourceMember(owner, ref.alias)
			if _, missing := value.(unavailableSourceValue); missing {
				if pkg, ok := owner.(*sourceModule); ok && len(pkg.paths) > 0 {
					value = l.imported(name + "." + ref.alias.string())
				}
			}

			m.globals[step.children[0].operand.(STR)] = value
		case sourceImportStar:
			l.importStar(m, m.absoluteImport(step.operand.(string), step.slot))
		case sourceDefine:
			name := step.operand.(STR)
			ref := sourceFunctionRef{module: m, index: step.slot}
			var value any = ref

			// A decorator sees the binding before the def publishes its name.
			// The registered function survives later changes to that binding.
			for _, decorator := range slices.Backward(step.children[0].children) {
				if _, register := m.declaration(decorator).(sourceMacroDecorator); register {
					if _, isFunction := value.(sourceFunctionRef); isFunction && l.callbacks[name] == nil {
						if cb := m.registration(name, ref, step.children[1:]); cb != nil {
							l.callbacks[name] = cb
						}
					}
				} else {
					value = unavailableSourceValue{}
				}
			}

			m.globals[name] = value
		case sourceBind:
			m.globals[step.operand.(STR)] = m.declaration(step.children[0])
		case sourceDelete:
			delete(m.globals, step.operand.(STR))
		}
	}
}

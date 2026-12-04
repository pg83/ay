package main

import (
	"iter"
	"regexp"
	"slices"
	"strings"
)

var notsLockfilePlugin = internStr("build/plugins/lib/nots/package_manager/lockfile.py")

type notsLockfileContract struct {
	registryOnly bool
	acceptV6     bool
}

var notsLockfileContractFact = newFact("nots-lockfile-contract", 2, func(_ string, data [][]byte, w *FactWriter) {
	source := parseNotsLockfileSource(string(concatChunks(data)))
	w.flag(!source.calls("Lockfile.get_packages_meta", source.usesResolvedTarball))
	w.flag(source.calls("Lockfile.read", source.acceptsV6))
}, func(r *FactReader, _ string) notsLockfileContract {
	return notsLockfileContract{registryOnly: r.int() != 0, acceptV6: r.int() != 0}
})

func (pm *IncludeParserManager) notsLockfileContract() notsLockfileContract {
	if !pm.fs.isFile(srcRootRel, notsLockfilePlugin.string()) {
		return notsLockfileContract{acceptV6: true}
	}
	return fact(pm.fs, notsLockfileContractFact, notsLockfilePlugin)
}

type notsPythonStatement struct {
	indent int
	tokens []string
}

// Keep logical statement boundaries and ignore the contents of comments and
// strings. Only the small slice of Python read by the lockfile API is inspected.
var notsPythonToken = regexp.MustCompile(`(?s:""".*?"""|'''.*?''')|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|#[^\r\n]*|\\\r?\n|\r?\n|[ \t\f]+|[\pL\pN_]+|==|!=|.`)

func notsPythonStatements(src string) iter.Seq[notsPythonStatement] {
	return func(yield func(notsPythonStatement) bool) {
		var line notsPythonStatement
		start, depth := 0, 0
		for _, match := range notsPythonToken.FindAllStringIndex(src, -1) {
			token := src[match[0]:match[1]]
			switch token[0] {
			case '#', ' ', '\t', '\f':
				continue
			case '\\':
				if len(token) > 1 {
					continue
				}
			case '\n', '\r':
				if depth == 0 {
					if len(line.tokens) > 0 && !yield(line) {
						return
					}
					line = notsPythonStatement{}
					start = match[1]
				}
				continue
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
			}
			if len(line.tokens) == 0 {
				for _, c := range src[start:match[0]] {
					switch c {
					case ' ':
						line.indent++
					case '\t':
						line.indent += 8 - line.indent%8
					case '\f':
						line.indent = 0
					}
				}
			}
			line.tokens = append(line.tokens, token)
		}
		if len(line.tokens) > 0 {
			yield(line)
		}
	}
}

type notsLockfileSource struct {
	functions map[string][]notsPythonStatement
	strings   map[string]string
}

func parseNotsLockfileSource(src string) notsLockfileSource {
	type scope struct {
		indent   int
		name     string
		function bool
	}
	var scopes []scope
	source := notsLockfileSource{make(map[string][]notsPythonStatement), make(map[string]string)}
	for line := range notsPythonStatements(src) {
		for len(scopes) > 0 && line.indent <= scopes[len(scopes)-1].indent {
			scopes = scopes[:len(scopes)-1]
		}
		t := line.tokens
		if len(t) > 1 && (t[0] == "def" || t[0] == "class") {
			name := t[1]
			if len(scopes) > 0 {
				name = scopes[len(scopes)-1].name + "." + name
			}
			isFunction := t[0] == "def"
			if isFunction {
				source.functions[name] = nil
			}
			scopes = append(scopes, scope{line.indent, name, isFunction})
		} else if len(scopes) > 0 && scopes[len(scopes)-1].function {
			name := scopes[len(scopes)-1].name
			source.functions[name] = append(source.functions[name], line)
		} else if line.indent == 0 && len(t) == 3 && t[1] == "=" {
			if value, ok := notsPythonString(t[2]); ok {
				source.strings[t[0]] = value
			}
		}
	}
	return source
}

func notsPythonString(token string) (string, bool) {
	if len(token) >= 2 && (token[0] == '\'' || token[0] == '"') && token[0] == token[len(token)-1] {
		return token[1 : len(token)-1], true
	}
	return "", false
}

func (src notsLockfileSource) stringToken(token string) string {
	if s, ok := notsPythonString(token); ok {
		return s
	}
	return src.strings[token]
}

func notsPythonMappingReceiver(tokens []string, key int) string {
	if key >= 2 && tokens[key-1] == "[" && key+1 < len(tokens) && tokens[key+1] == "]" {
		return tokens[key-2]
	}
	if key >= 4 && tokens[key-3] == "." && tokens[key-2] == "get" && tokens[key-1] == "(" {
		return tokens[key-4]
	}
	return ""
}

// PackageManager imports Lockfile from this module. Walk only local bindings
// reached from its two methods. A qualified reference to an imported function
// or an object method cannot resolve to a global function of the same name.
func (src notsLockfileSource) calls(entry string, match func([]notsPythonStatement) bool) bool {
	visited := make(map[string]bool)
	pending := []string{entry}
	for len(pending) > 0 {
		name := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		body, local := src.functions[name]
		if !local || visited[name] {
			continue
		}
		visited[name] = true
		if match(body) {
			return true
		}
		owner, _, _ := strings.Cut(name, ".")
		for _, line := range body {
			t := line.tokens
			for i := 1; i < len(t); i++ {
				if t[i] != "(" {
					continue
				}
				callee := t[i-1]
				if i >= 3 && t[i-2] == "." {
					if i >= 5 && t[i-4] == "." {
						continue
					}
					receiver := t[i-3]
					if receiver == "self" || receiver == "cls" {
						receiver = owner
					}
					callee = receiver + "." + callee
				}
				if _, exists := src.functions[callee]; exists {
					pending = append(pending, callee)
				}
			}
		}
	}
	return false
}

func (src notsLockfileSource) acceptsV6(body []notsPythonStatement) bool {
	version := make(map[string]bool)
	for i, line := range body {
		t := line.tokens
		if len(t) >= 3 && t[1] == "=" {
			for j := 2; j < len(t); j++ {
				if version[t[j]] || src.stringToken(t[j]) == "lockfileVersion" && notsPythonMappingReceiver(t, j) != "" {
					version[t[0]] = true
					break
				}
			}
		}
		if t[0] != "if" {
			continue
		}
		colon := slices.Index(t, ":")
		if colon < 0 {
			continue
		}
		if colon+1 < len(t) {
			if t[colon+1] != "raise" {
				continue
			}
		} else if i+1 == len(body) || body[i+1].indent <= line.indent || body[i+1].tokens[0] != "raise" {
			continue
		}
		for j := 2; j+1 < colon; j++ {
			if t[j] == "!=" && (version[t[j-1]] && src.stringToken(t[j+1]) == "6.0" ||
				version[t[j+1]] && src.stringToken(t[j-1]) == "6.0") {
				return true
			}
		}
	}
	return false
}

func (src notsLockfileSource) usesResolvedTarball(body []notsPythonStatement) bool {
	// Follow the resolution URL through the assignments that feed the
	// returned metadata, including calls that normalize the URL and path.
	resolution := make(map[string]bool)
	explicit := make(map[string]bool)
	for _, line := range body {
		t := line.tokens
		if len(t) > 2 && t[1] == "=" {
			if len(t) == 3 && resolution[t[2]] {
				resolution[t[0]] = true
			}
			for i := 2; i < len(t); i++ {
				field := src.stringToken(t[i])
				receiver := notsPythonMappingReceiver(t, i)
				if field == "resolution" && receiver != "" {
					resolution[t[0]] = true
				}
				if field == "tarball" && resolution[receiver] || explicit[t[i]] {
					explicit[t[0]] = true
				}
			}
		}
		if t[0] == "return" && slices.Contains(t, "LockfilePackageMeta") && slices.ContainsFunc(t, func(token string) bool { return explicit[token] }) {
			return true
		}
	}
	return false
}

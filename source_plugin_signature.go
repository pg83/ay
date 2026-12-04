package main

type registeredSourceCallback struct {
	name     STR
	function sourceFunctionRef
	sig      ConfMacroSignature
	defaults []any
}

func (m *sourceModule) registration(name STR, fn sourceFunctionRef, params []sourceOp) *registeredSourceCallback {
	if len(params) == 0 || params[0].code != sourcePositionalParameter {
		return nil
	}
	unit := params[0].children
	if len(unit) != 1 || m.declaration(unit[0]) != (sourceUnitAnnotation{}) {
		return nil
	}

	cb := &registeredSourceCallback{name: name, function: fn}
	stringType := sourceBuiltinValue(internStr("str"))
	boolType := sourceBuiltinValue(internStr("bool"))

	for _, param := range params[1:] {
		if len(param.children) == 0 {
			return nil
		}
		typ := m.declaration(param.children[0])
		if param.code == sourceReturn {
			if typ != nil {
				return nil
			}
			continue
		}

		name := param.operand.(STR)
		switch param.code {
		case sourcePositionalParameter, sourceVariadicParameter:
			if typ != stringType || len(param.children) != 1 {
				return nil
			}
			if param.code == sourceVariadicParameter {
				cb.sig.vararg = name
			} else {
				cb.sig.positional = append(cb.sig.positional, name)
			}
		case sourceKeywordParameter:
			if len(param.children) != 2 {
				return nil
			}
			value := m.declaration(param.children[1])
			if _, unsupported := value.(unavailableSourceValue); unsupported {
				return nil
			}
			keyword := ConfKeyword{name: name}
			switch typ {
			case boolType:
				if sourceTruth(value) {
					return nil
				}
				keyword.kind = confKeywordFlag
			case stringType:
				if _, ok := value.(string); !ok {
					return nil
				}
				keyword.kind = confKeywordScalar
			case sourceStringArrayAnnotation{}:
				keyword.kind = confKeywordArray
			default:
				return nil
			}
			cb.sig.keywords = append(cb.sig.keywords, keyword)
			cb.defaults = append(cb.defaults, value)
		}
	}
	return cb
}

func appendSourceOperands(dst []any, args []ANY) []any {
	for i := range args {
		dst = append(dst, &args[i])
	}

	return dst
}

func (cb *registeredSourceCallback) bind(runtime *sourceRuntime, args []ANY) ([]any, []any, string) {
	sig := &cb.sig
	pos, kw := len(sig.positional), len(sig.keywords)
	if kw == 0 && len(args) >= pos && (sig.vararg != 0 || len(args) == pos) {
		words := runtime.slots(len(args) + 1)
		words[0] = sourceUnit{}

		return appendSourceOperands(words[:1], args), nil, ""
	}

	bindings := BumpAllocator[confMacroBinding]{next: 8}
	arrays := BumpAllocator[ANY]{next: 8}
	bound, failure := sig.bindArguments(args, &bindings, &arrays)
	if failure != "" {
		return nil, nil, "Failed to call " + cb.name.string() + ": " + failure
	}

	words := runtime.slots(len(args) + 1)[:1]
	words[0] = sourceUnit{}
	for _, binding := range bound[kw:] {
		words = appendSourceOperands(words, binding.values)
	}

	keywordValues := runtime.slots(kw)
	copy(keywordValues, cb.defaults)
	for i, keyword := range sig.keywords {
		binding := &bound[i]
		if !binding.bound {
			continue
		}
		switch keyword.kind {
		case confKeywordFlag:
			keywordValues[i] = true
		case confKeywordScalar:
			keywordValues[i] = &binding.values[0]
		case confKeywordArray:
			items := appendSourceOperands(runtime.slots(len(binding.values))[:0], binding.values)
			keywordValues[i] = runtime.tuple(items)
		}
	}

	return words, keywordValues, ""
}

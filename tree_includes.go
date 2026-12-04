package main

import "strconv"

var includeKinds = func() (kinds [includeParserRosTopic + 1]*FactKind) {
	for i := range kinds {
		version := uint32(1)

		if IncludeParserKind(i) == includeParserGoCgo {
			version = 2
		}

		kinds[i] = newFactKind("inc."+strconv.Itoa(i), version)
	}

	return kinds
}()

var emptyDirectives = []IncludeDirective{}

const (
	includeFlagOutput = 1 << (8 + iota)
	includeFlagPath
	includeFlagBuild
)

func parseIncludes(parser IncludeDirectiveParser, rel string, data [][]byte, a *BumpAllocator[IncludeDirective]) ParsedIncludeSet {
	if first := data[0]; len(first) >= 3 && first[0] == 0xEF && first[1] == 0xBB && first[2] == 0xBF {
		data[0] = first[3:]
	}

	return parser.parse(rel, data, a)
}

func encodeIncludes(set *ParsedIncludeSet, w *FactWriter) {
	for _, entries := range set {
		if entries == nil {
			w.int(0)
		} else {
			w.int(uint32(len(entries)) + 1)
		}
	}

	for _, entries := range set {
		for _, d := range entries {
			encodeDirective(w, d)
		}
	}
}

func encodeDirective(w *FactWriter, d IncludeDirective) {
	flags := uint32(d.kind)

	if d.outputInclude {
		flags |= includeFlagOutput
	}

	if v := d.target.vfs(); v != 0 {
		flags |= includeFlagPath

		if v.isBuild() {
			flags |= includeFlagBuild
		}

		w.str(v.rel())
	} else {
		w.str(d.target.str())
	}

	w.int(flags)
}

func decodeDirective(r *FactReader) IncludeDirective {
	target, flags := r.str(), r.int()
	d := IncludeDirective{kind: IncludeKind(flags), outputInclude: flags&includeFlagOutput != 0, target: target.any()}

	switch {
	case flags&includeFlagBuild != 0:
		d.target = target.build().any()
	case flags&includeFlagPath != 0:
		d.target = target.source().any()
	}

	return d
}

func decodeIncludes(r *FactReader, a *BumpAllocator[IncludeDirective]) ParsedIncludeSet {
	var set ParsedIncludeSet
	var counts [parsedIncludeBucketCount]uint32

	for i := range counts {
		counts[i] = r.int()
	}

	for i, count := range counts {
		if count == 0 {
			continue
		}

		n := int(count - 1)

		if n == 0 {
			set[i] = emptyDirectives

			continue
		}

		block := a.alloc(n)

		for k := 0; k < n; k++ {
			block[k] = decodeDirective(r)
		}

		a.commit(n)
		set[i] = block[:n:n]
	}

	return set
}

func (fs *Tree) includes(file STR, parser IncludeDirectiveParser, a *BumpAllocator[IncludeDirective]) ParsedIncludeSet {
	if fs.store == nil {
		return parseIncludes(parser, file.string(), fs.readPath(file), a)
	}

	r, slot, ok := fs.factFind(includeKinds[includeParserKind(parser)], file)

	if ok {
		return decodeIncludes(&r, a)
	}

	set := parseIncludes(parser, slot.rel, fs.factRead(file, &slot), a)

	if slot.keyed {
		w := factWriters.get()

		encodeIncludes(&set, w)
		fs.factPut(&slot, w.finish())
		factWriters.put(w)
	}

	return set
}

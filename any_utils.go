package main

import "strings"

var joinAnysScratch []byte

func appendArgGroupStr(dst []ANY, srcs ...[]ANY) []ANY {
	for _, s := range srcs {
		for _, a := range s {
			for _, tok := range strings.Fields(a.string()) {
				dst = append(dst, internStr(tok).any())
			}
		}
	}

	return dst
}

func appendANYText(b []byte, a ANY) []byte {
	v := a.vfs()

	if v == 0 {
		return append(b, a.str().string()...)
	}

	if rel := v.relString(); rel != "" {
		return append(append(b, v.prefix()...), rel...)
	}

	return append(b, v.prefix()[:vfsPrefixLen-1]...)
}

// Whether the text of the value ends with the suffix, without building the text of a path.
func anyHasSuffix(a ANY, suffix string) bool {
	v := a.vfs()

	if v == 0 {
		return strings.HasSuffix(a.str().string(), suffix)
	}

	if rel := v.relString(); rel != "" && len(suffix) <= len(rel) {
		return strings.HasSuffix(rel, suffix)
	}

	return strings.HasSuffix(v.string(), suffix)
}

// Whether the text of a word with the prefix before it ends with the suffix; the text is
// built only when the word is shorter than the suffix.
func prefixedHasSuffix(prefix string, a ANY, suffix string) bool {
	if v := a.vfs(); v != 0 {
		if rel := v.relString(); rel != "" && len(suffix) <= len(rel) {
			return strings.HasSuffix(rel, suffix)
		}
	} else if text := a.str().string(); len(suffix) <= len(text) {
		return strings.HasSuffix(text, suffix)
	}

	return strings.HasSuffix(prefix+a.string(), suffix)
}

func strStrings(ids []STR) []string {
	out := make([]string, 0, len(ids))

	for _, id := range ids {
		out = append(out, id.string())
	}

	return out
}

func anyStrs(as []ANY) []string {
	out := make([]string, 0, len(as))

	for _, a := range as {
		out = append(out, a.string())
	}

	return out
}

func appendAnyLists(dst []ANY, srcs ...[]ANY) []ANY {
	for _, s := range srcs {
		dst = append(dst, s...)
	}

	return dst
}

func appendInternAnys(dst []ANY, ss []string) []ANY {
	for _, s := range ss {
		dst = append(dst, internStr(s).any())
	}

	return dst
}

func anysOf(items ...string) []ANY {
	return internAnys(items)
}

func internStrs(ss []string) []STR {
	if len(ss) == 0 {
		return nil
	}

	out := make([]STR, len(ss))

	for i, s := range ss {
		out[i] = internStr(s)
	}

	return out
}

func internAnys(ss []string) []ANY {
	if len(ss) == 0 {
		return nil
	}

	out := make([]ANY, len(ss))

	for i, s := range ss {
		out[i] = internAny(s)
	}

	return out
}

func anyStrings(items []ANY) []string {
	out := make([]string, len(items))

	for i, item := range items {
		out[i] = item.string()
	}

	return out
}

func internAnyWords(args []ANY) STR {
	n := max(len(args)-1, 0)

	for _, arg := range args {
		rel := arg.relOrSelf().string()

		n += len(rel)

		if arg.vfs() != 0 {
			n += vfsPrefixLen

			if rel == "" {
				n--
			}
		}
	}

	block := internTable.bytes.alloc(n)
	k := 0

	for i, arg := range args {
		if i > 0 {
			block[k] = ' '
			k++
		}

		rel := arg.relOrSelf().string()

		if v := arg.vfs(); v != 0 {
			prefix := v.prefix()

			if rel == "" {
				prefix = prefix[:len(prefix)-1]
			}

			k += copy(block[k:], prefix)
		}

		k += copy(block[k:], rel)
	}

	return internBlock(block, k)
}

func prependAny(xs []ANY, x ANY) []ANY {
	xs = append(xs, 0)
	copy(xs[1:], xs)
	xs[0] = x

	return xs
}

func joinAnys(as []ANY, sep string) string {
	return joinAnysSTR(as, sep).string()
}

func joinAnysSTR(as []ANY, sep string) STR {
	if len(as) == 1 && as[0].vfs() == 0 {
		return as[0].str()
	}

	b := joinAnysScratch[:0]

	for i, a := range as {
		if i > 0 {
			b = append(b, sep...)
		}

		b = appendANYText(b, a)
	}

	joinAnysScratch = b

	return internBytes(b)
}

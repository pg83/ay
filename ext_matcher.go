package main

type ExtEntry[T any] struct {
	Ext string
	Val T
}

type ExtMatcher[T any] struct {
	darts  *Darts
	exts   []string
	values []T
}

func newExtMatcher[T any](entries []ExtEntry[T]) *ExtMatcher[T] {
	keys := make([]string, len(entries))
	exts := make([]string, len(entries))
	values := make([]T, len(entries))

	for i, e := range entries {
		keys[i] = reverseStr(e.Ext)
		exts[i] = e.Ext
		values[i] = e.Val
	}

	return &ExtMatcher[T]{darts: newDarts(keys), exts: exts, values: values}
}

// The place of the longest extension the path ends with.
func (m *ExtMatcher[T]) key(path string) (int, bool) {
	return m.darts.longestSuffixMatch(path)
}

func (m *ExtMatcher[T]) match(path string) (T, bool) {
	i, ok := m.key(path)

	if !ok {
		var zero T

		return zero, false
	}

	return m.values[i], true
}

package main

import "strings"

// filter_suite_type (devtools/ya/test/filter/__init__.py): --test-type selects the suites
// of the listed types, with the same set notation as the tag filter (a leading '-'
// excludes), and pytest also means py3test.
type TestTypeFilter struct {
	include map[string]bool
	exclude map[string]bool
}

func newTestTypeFilter(mf *MakeFlags) TestTypeFilter {
	filter := TestTypeFilter{}

	for _, value := range mf.testTypes {
		for _, expression := range testTagExpression.FindAllString(value, -1) {
			if expression == "" {
				continue
			}

			if name, excluded := strings.CutPrefix(expression, "-"); excluded {
				if filter.exclude == nil {
					filter.exclude = map[string]bool{}
				}

				filter.exclude[name] = true
			} else {
				if filter.include == nil {
					filter.include = map[string]bool{}
				}

				filter.include[strings.TrimPrefix(name, "+")] = true
			}
		}
	}

	for _, set := range [...]map[string]bool{filter.include, filter.exclude} {
		if set["pytest"] {
			set["py3test"] = true
		}
	}

	return filter
}

func (filter TestTypeFilter) matches(testType STR) bool {
	name := testType.string()

	if len(filter.include) > 0 && !filter.include[name] {
		return false
	}

	return !filter.exclude[name]
}

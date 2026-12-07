package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
)

var testTagExpression = regexp.MustCompile(`([+\-]?[\pL\pN_:]*)`)
var testTypeExpression = regexp.MustCompile(`[+\-]?[\pL\pN_.]+`)

type testTypeFilter struct {
	include map[STR]bool
	exclude map[STR]bool
}

func newTestTypeFilter(filters []string) testTypeFilter {
	if len(filters) == 0 {
		return testTypeFilter{}
	}

	f := testTypeFilter{include: map[STR]bool{}, exclude: map[STR]bool{}}
	pytest := slices.Contains(filters, "pytest")
	for _, filter := range filters {
		for _, expression := range testTypeExpression.FindAllString(filter, -1) {
			switch expression[0] {
			case '-':
				f.exclude[internStr(expression[1:])] = true
			default:
				name := strings.TrimPrefix(expression, "+")
				if !pytest && filter == "py2test" {
					name = "pytest"
				}
				f.include[internStr(name)] = true
			}
		}
	}
	if pytest {
		f.include[strPy3test] = true
	}
	return f
}

func (f testTypeFilter) matches(testType STR) bool {
	return (len(f.include) == 0 || f.include[testType]) && !f.exclude[testType]
}

type TestTagFilter struct {
	include map[string]bool
	exclude map[string]bool
}

func newTestTagFilter(mf *MakeFlags) TestTagFilter {
	filters := slices.Clone(mf.testTags)

	if value := os.Getenv("YA_TEST_TAG"); value != "" {
		filters = append(filters, value)
	}

	if (mf.globalFlags["AUTOCHECK"] == "yes" || mf.runTests < 3) && !slices.ContainsFunc(filters, func(value string) bool { return strings.Contains(value, "ya:not_autocheck") }) {
		filters = append(filters, "-ya:not_autocheck")
	}

	filter := TestTagFilter{include: map[string]bool{}, exclude: map[string]bool{}}

	for _, value := range filters {
		for _, expression := range testTagExpression.FindAllString(value, -1) {
			if expression == "" {
				continue
			}

			if expression[0] == '-' {
				filter.exclude[expression[1:]] = true
			} else {
				filter.include[strings.TrimPrefix(expression, "+")] = true
			}
		}
	}

	for tag := range filter.include {
		if filter.exclude[tag] {
			throwFmt("test tag include and exclude filters intersect: %s", tag)
		}
	}

	if !filter.include["ya:manual"] {
		filter.exclude["ya:manual"] = true
	}

	return filter
}

func (filter TestTagFilter) matches(tags []string) bool {
	if filter.include["ya:anytag"] {
		return true
	}

	if len(tags) == 0 {
		tags = []string{"ya:notags"}
	}

	match := len(filter.include) == 0

	for _, tag := range tags {
		if filter.exclude[tag] {
			return false
		}

		match = match || filter.include[tag]
	}

	return match
}

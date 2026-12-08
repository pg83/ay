package main

import (
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

func readYaConfSection(fs *Tree, rel, wantSection string) map[string]string {
	return yaConfStringTable(readYaConf(fs, rel)[wantSection])
}

func readYaConf(fs *Tree, rel string) map[string]any {
	var root map[string]any

	if _, err := toml.Decode(string(concatChunks(fs.read(rel))), &root); err != nil {
		fmt.Fprintf(os.Stderr, "\x1b[33mWarn: Failed to load %s: %v\x1b[0m\n", rel, err)

		return nil
	}

	return root
}

func yaConfForHandler(conf map[string]any, handler string) map[string]any {
	plane, ok := conf[handler].(map[string]any)

	if !ok {
		return conf
	}

	out := maps.Clone(conf)

	for _, name := range slices.Sorted(maps.Keys(plane)) {
		value := plane[name]

		if name == "flags" || name == "host_platform_flags" {
			base, _ := out[name].(map[string]any)
			update, _ := value.(map[string]any)
			merged := maps.Clone(base)

			if merged == nil {
				merged = map[string]any{}
			}

			maps.Copy(merged, update)

			value = merged
		}

		out[name] = value
	}

	return out
}

func pythonInt(v any) int {
	switch x := v.(type) {
	case bool:
		if x {
			return 1
		}

		return 0
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))

		if err != nil {
			throwFmt("invalid literal for int() with base 10: %s", pyRepr(x))
		}

		return n
	}

	throwFmt("int() argument must be a string, a bytes-like object or a real number, not '%s'", pythonTypeName(v))

	return 0
}

func pythonTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int64:
		return x != 0
	case float64:
		return x != 0
	case []any:
		return len(x) > 0
	case []map[string]any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}

	return true
}

func yaConfStringTable(v any) map[string]string {
	tbl, ok := v.(map[string]any)

	if !ok {
		return map[string]string{}
	}

	out := make(map[string]string, len(tbl))

	for _, k := range slices.Sorted(maps.Keys(tbl)) {
		out[k] = yaConfFlagValue(tbl[k])
	}

	return out
}

func yaConfFlagValue(v any) string {
	s, ok := v.(string)

	if !ok {
		throwFmt("can only concatenate str (not \"%s\") to str", pythonTypeName(v))
	}

	return s
}

func pythonTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case int64, int:
		return "int"
	case float64:
		return "float"
	case []any, []map[string]any:
		return "list"
	case map[string]any:
		return "dict"
	}

	return fmt.Sprintf("%T", v)
}

func hostOS() OS {
	return OS(chaosHostOS(runtime.GOOS))
}

func hostISA() ISA {
	goarch := chaosHostArch(runtime.GOARCH)

	switch goarch {
	case "amd64":
		return ISAX8664
	case "arm64":
		if goos := chaosHostOS(runtime.GOOS); goos == "darwin" || goos == "ios" {
			return ISAArm64
		}

		return ISAAArch64
	default:
		return ISA(goarch)
	}
}

func resolvePlatform(s string) (OS, ISA) {
	if s == "" {
		return hostOS(), hostISA()
	}

	return parsePlatformID(s)
}

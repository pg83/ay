package main

import (
	"slices"
	"strings"
)

// TDirParser::CanSetPrivateVariable (devtools/ymake/makefile_loader.cpp): a makefile may
// write a variable whose name starts with an underscore when the configuration does not
// define it, or when the configuration lists it in _UNPRIVATE_VARS, which is expanded once
// the configuration is loaded and marks those variables (devtools/ymake/conf.cpp).
func (c *Conf) canWritePrivate(name ENV) bool {
	if c.defined == nil {
		c.defined = map[ENV]bool{}

		// CommandConf holds the assignments at the top level of the configuration; those of
		// module blocks and when blocks are conditions, not definitions.
		for _, file := range c.tables.files {
			for _, stmt := range file.stmts {
				if stmt.branch == 0 && stmt.name != 0 {
					c.defined[stmt.name] = true
				}
			}
		}
	}

	if !c.defined[name] {
		return true
	}

	unprivate := strings.Fields(c.platformEnv.string(internEnv("_UNPRIVATE_VARS")))

	return slices.Contains(unprivate, name.string())
}

// TEvalContext::VarStatement (devtools/ymake/lang/eval_context.cpp) refuses a setter of a
// makefile that writes a private variable, with a syntax error at the statement, and goes
// on with the next statement.
func (ctx *GenCtx) refusesPrivateWrite(modulePath string, setter, variable string, line int, onWarn func(Warn), platform *Platform) bool {
	if platform.conf.canWritePrivate(internEnv(variable)) {
		return false
	}

	row, col := ctx.statementEnd(modulePath, line, setter)

	onWarn(Warn{
		Kind:  WarnSyntax,
		Where: makeFileWhere(modulePath),
		Error: setter + " cannot write private variable [[alt1]]" + variable + "[[rst]] in a makefile",
		Row:   row, Column: col,
	})

	return true
}

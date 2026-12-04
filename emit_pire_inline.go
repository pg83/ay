package main

var pireInlineKV = KV{P: pkPI, PC: pcYellow}

func (e *EmitContext) emitPireInline(input, output VFS) {
	stmt := &RunProgramStmt{
		KV:             &pireInlineKV,
		ToolPath:       strLibraryCppRegexPireInline.any(),
		Args:           []ANY{argDashO.any(), output.any(), input.any()},
		INFiles:        []ANY{input.any()},
		OUTFiles:       []ANY{output.any()},
		OutputIncludes: []ANY{output.any()},
	}
	e.emitRunProgramStmt(stmt, e.prepareRunProgramOutputs(stmt))
}

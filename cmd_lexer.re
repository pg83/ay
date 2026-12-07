package main

// The lexer of ymake command templates (.CMD), after the Ragel machine
// YMakeLexer in devtools/ymake/lang/parser_lexer.rl6: one scanner per mode,
// the longest match wins and a tie goes to the first rule.

type CmdTok uint8

const (
	cmdTokEnd CmdTok = iota
	cmdTokRaw
	cmdTokNoop
	cmdTokVariable
	cmdTokEvalBegin
	cmdTokLParen
	cmdTokRParen
	cmdTokSingleQuote
	cmdTokDoubleQuote
	cmdTokCmdSep
	cmdTokSpace
	cmdTokEvalEnd
	cmdTokModArg
	cmdTokModSep
	cmdTokModEnd
	cmdTokIdentifier
	cmdTokString
	cmdTokModText
	cmdTokModVar
	cmdTokModEval
)

type CmdLexMode uint8

const (
	cmdLexCommand CmdLexMode = iota
	cmdLexSingle
	cmdLexDouble
	cmdLexEval
	cmdLexModArg
)

/*!re2c
	cid = [A-Za-z_] [A-Za-z0-9_]*;
	cws = [ \t\r\n\v\f];
	cesc = "\\" [\x00-\xff];
	cnoop = "$(" [^()]* ")";
*/

func cmdScanCommand(yyinput string, yycursor int) (CmdTok, int) {
	yymarker := yycursor
	yylimit := len(yyinput)
	/*!re2c
	re2c:yyfill:enable = 0;
	re2c:eof = 0;
	re2c:define:YYCTYPE = byte;
	re2c:define:YYPEEK = "yyPeekS(yyinput, yycursor)";
	re2c:define:YYSKIP = "yycursor += 1";
	re2c:define:YYBACKUP = "yymarker = yycursor";
	re2c:define:YYRESTORE = "yycursor = yymarker";
	re2c:define:YYLESSTHAN = "yylimit <= yycursor";

	"(" { return cmdTokLParen, yycursor }
	")" { return cmdTokRParen, yycursor }
	(cesc | [^ \t\r\n\v\f&'"\\$()])+ { return cmdTokRaw, yycursor }
	"$" { return cmdTokRaw, yycursor }
	"'" { return cmdTokSingleQuote, yycursor }
	"\"" { return cmdTokDoubleQuote, yycursor }
	cnoop { return cmdTokNoop, yycursor }
	"$" cid { return cmdTokVariable, yycursor }
	"${" { return cmdTokEvalBegin, yycursor }
	"&&" { return cmdTokCmdSep, yycursor }
	cws+ { return cmdTokSpace, yycursor }
	* { return cmdTokEnd, -1 }
	$ { return cmdTokEnd, -1 }
	*/
}

func cmdScanSingle(yyinput string, yycursor int) (CmdTok, int) {
	yymarker := yycursor
	yylimit := len(yyinput)
	/*!re2c
	re2c:yyfill:enable = 0;
	re2c:eof = 0;
	re2c:define:YYCTYPE = byte;
	re2c:define:YYPEEK = "yyPeekS(yyinput, yycursor)";
	re2c:define:YYSKIP = "yycursor += 1";
	re2c:define:YYBACKUP = "yymarker = yycursor";
	re2c:define:YYRESTORE = "yycursor = yymarker";
	re2c:define:YYLESSTHAN = "yylimit <= yycursor";

	"'" { return cmdTokSingleQuote, yycursor }
	(cesc | [^$'\\])+ { return cmdTokRaw, yycursor }
	cnoop { return cmdTokNoop, yycursor }
	"$" cid { return cmdTokVariable, yycursor }
	"${" { return cmdTokEvalBegin, yycursor }
	* { return cmdTokEnd, -1 }
	$ { return cmdTokEnd, -1 }
	*/
}

func cmdScanDouble(yyinput string, yycursor int) (CmdTok, int) {
	yymarker := yycursor
	yylimit := len(yyinput)
	/*!re2c
	re2c:yyfill:enable = 0;
	re2c:eof = 0;
	re2c:define:YYCTYPE = byte;
	re2c:define:YYPEEK = "yyPeekS(yyinput, yycursor)";
	re2c:define:YYSKIP = "yycursor += 1";
	re2c:define:YYBACKUP = "yymarker = yycursor";
	re2c:define:YYRESTORE = "yycursor = yymarker";
	re2c:define:YYLESSTHAN = "yylimit <= yycursor";

	"\"" { return cmdTokDoubleQuote, yycursor }
	(cesc | [^$"\\])+ { return cmdTokRaw, yycursor }
	cnoop { return cmdTokNoop, yycursor }
	"$" cid { return cmdTokVariable, yycursor }
	"${" { return cmdTokEvalBegin, yycursor }
	* { return cmdTokEnd, -1 }
	$ { return cmdTokEnd, -1 }
	*/
}

func cmdScanEval(yyinput string, yycursor int) (CmdTok, int) {
	yymarker := yycursor
	yylimit := len(yyinput)
	/*!re2c
	re2c:yyfill:enable = 0;
	re2c:eof = 0;
	re2c:define:YYCTYPE = byte;
	re2c:define:YYPEEK = "yyPeekS(yyinput, yycursor)";
	re2c:define:YYSKIP = "yycursor += 1";
	re2c:define:YYBACKUP = "yymarker = yycursor";
	re2c:define:YYRESTORE = "yycursor = yymarker";
	re2c:define:YYLESSTHAN = "yylimit <= yycursor";

	"}" { return cmdTokEvalEnd, yycursor }
	"=" { return cmdTokModArg, yycursor }
	";" { return cmdTokModSep, yycursor }
	":" { return cmdTokModEnd, yycursor }
	"\"" (cesc | [^"\\])* "\"" { return cmdTokString, yycursor }
	cid { return cmdTokIdentifier, yycursor }
	* { return cmdTokEnd, -1 }
	$ { return cmdTokEnd, -1 }
	*/
}

func cmdScanModArg(yyinput string, yycursor int) (CmdTok, int) {
	yymarker := yycursor
	yylimit := len(yyinput)
	/*!re2c
	re2c:yyfill:enable = 0;
	re2c:eof = 0;
	re2c:define:YYCTYPE = byte;
	re2c:define:YYPEEK = "yyPeekS(yyinput, yycursor)";
	re2c:define:YYSKIP = "yycursor += 1";
	re2c:define:YYBACKUP = "yymarker = yycursor";
	re2c:define:YYRESTORE = "yycursor = yymarker";
	re2c:define:YYLESSTHAN = "yylimit <= yycursor";

	("\\" [$;:\\] | [^$;:\\])+ { return cmdTokModText, yycursor }
	"$" cid { return cmdTokModVar, yycursor }
	"${" cid "}" { return cmdTokModEval, yycursor }
	";" { return cmdTokModSep, yycursor }
	":" { return cmdTokModEnd, yycursor }
	* { return cmdTokEnd, -1 }
	$ { return cmdTokEnd, -1 }
	*/
}

// CmdLexer keeps the mode stack of TLexer::Next.
type CmdLexer struct {
	src   string
	pos   int
	mode  CmdLexMode
	stack []CmdLexMode
}

func (l *CmdLexer) clone() CmdLexer {
	c := *l

	c.stack = append([]CmdLexMode(nil), l.stack...)

	return c
}

func (l *CmdLexer) push(mode CmdLexMode) {
	l.stack = append(l.stack, l.mode)
	l.mode = mode
}

func (l *CmdLexer) pop() {
	l.mode = l.stack[len(l.stack)-1]
	l.stack = l.stack[:len(l.stack)-1]
}

func (l *CmdLexer) next() (CmdTok, string) {
	if l.pos == len(l.src) {
		return cmdTokEnd, ""
	}

	var kind CmdTok
	var end int

	switch l.mode {
	case cmdLexCommand:
		kind, end = cmdScanCommand(l.src, l.pos)
	case cmdLexSingle:
		kind, end = cmdScanSingle(l.src, l.pos)
	case cmdLexDouble:
		kind, end = cmdScanDouble(l.src, l.pos)
	case cmdLexEval:
		kind, end = cmdScanEval(l.src, l.pos)
	default:
		kind, end = cmdScanModArg(l.src, l.pos)
	}

	if end < 0 {
		throwFmt("could not parse command: lexer error at %d\n%s", l.pos, l.src)
	}

	text := l.src[l.pos:end]

	l.pos = end

	switch kind {
	case cmdTokSingleQuote:
		if l.mode == cmdLexSingle {
			l.pop()
		} else {
			l.push(cmdLexSingle)
		}
	case cmdTokDoubleQuote:
		if l.mode == cmdLexDouble {
			l.pop()
		} else {
			l.push(cmdLexDouble)
		}
	case cmdTokEvalBegin:
		l.push(cmdLexEval)
	case cmdTokEvalEnd:
		l.pop()
	case cmdTokModArg:
		l.push(cmdLexModArg)
	case cmdTokModSep, cmdTokModEnd:
		if l.mode == cmdLexModArg {
			l.pop()
		}
	}

	return kind, text
}

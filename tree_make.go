package main

import (
	"bytes"
	"strconv"
	"strings"
)

var (
	kindStmtEnd    = newFactKind("make.end", 1)
	kindArgEnd     = newFactKind("make.arg-end", 1)
	kindSrcContext = newFactKind("src.context", 1)
	kindMake       = newFactKind("make", 2)
)

const (
	makeTapeRaw   = 1 << 8
	makeTapeEnd   = 1 << 9
	makeTapeError = 1
)

type StmtEnd struct {
	line int32
	name STR
	row  int32
	col  int32
}

func (l *Lexer) statementEnd(tok *Token) {
	if l.tape.replaying {
		return
	}

	pos := 0

	if tok.line > 1 {
		pos = tok.lineOff + len(l.orig) - len(l.src)
	}

	row, col := statementEndFrom(l.orig, pos, tok.line, tok.string())

	tok.endRow, tok.endCol = int32(row), int32(col)
	l.tape.end(tok)
}

func (t *MakeTape) end(tok *Token) {
	t.w.ints[len(t.w.ints)-3] |= makeTapeEnd
	t.w.int(uint32(tok.endRow))
	t.w.int(uint32(tok.endCol))
}

func (fs *Tree) statementEnd(file string, line int, name string) (int, int) {
	if fs.store != nil {
		ends, _ := fs.stmtEnds.get(interned(file))

		for _, e := range ends {
			if int(e.line) == line && e.name.string() == name {
				return int(e.row), int(e.col)
			}
		}
	}

	return fs.sourcePoint(kindStmtEnd, file, strconv.Itoa(line)+"\x00"+name, func(src []byte) (int, int) {
		return statementEnd(src, line, name)
	})
}

func (fs *Tree) argumentEnd(file, arg string) (int, int) {
	return fs.sourcePoint(kindArgEnd, file, arg, func(src []byte) (int, int) {
		if i := bytes.Index(src, []byte(arg)); i >= 0 {
			return statementEnd(src, 1+bytes.Count(src[:i], []byte{'\n'}), arg)
		}

		return 0, 0
	})
}

func (fs *Tree) sourcePoint(kind *FactKind, file, param string, find func(src []byte) (int, int)) (int, int) {
	w := factWriters.get()

	r := fs.loadFactParam(kind, internStr(file), param, w, func(_ string, data [][]byte, w *FactWriter) {
		row, col := find(concatChunks(data))

		w.int(uint32(row))
		w.int(uint32(col))
	})

	row, col := int(r.int()), int(r.int())

	factWriters.put(w)

	return row, col
}

func (fs *Tree) sourceContext(file string, line, col, radius int) string {
	if fs.store == nil {
		src := concatChunks(fs.read(file))

		return lexerContext(src, sourceOffset(src, line, col), radius)
	}

	w := factWriters.get()
	param := strconv.Itoa(line) + ":" + strconv.Itoa(col) + ":" + strconv.Itoa(radius)

	r := fs.loadFactParam(kindSrcContext, internStr(file), param, w, func(_ string, data [][]byte, w *FactWriter) {
		src := concatChunks(data)

		w.text(lexerContext(src, sourceOffset(src, line, col), radius))
	})

	text := r.text()

	factWriters.put(w)

	return text
}

type MakeTape struct {
	replaying bool
	w         *FactWriter
	count     uint32
	err       *ParseError
	r         FactReader
	left      uint32
}

func (t *MakeTape) record(tok Token) {
	flags := uint32(tok.kind)

	t.count++
	t.w.str(tok.id)

	if tok.raw != 0 {
		flags |= makeTapeRaw
		t.w.str(tok.raw)
	}

	t.w.int(flags)
	t.w.int(uint32(tok.line))
	t.w.int(uint32(tok.col))
}

func (t *MakeTape) fail(pe *ParseError) {
	t.err = pe
}

func (t *MakeTape) finish() []uint32 {
	t.w.ints[0] = t.count

	if t.err == nil {
		t.w.int(0)
	} else {
		t.w.int(makeTapeError)
		t.w.int(uint32(t.err.Line))
		t.w.int(uint32(t.err.Col))
		t.w.text(t.err.Message)
	}

	return t.w.finish()
}

func (t *MakeTape) next(name string) Token {
	if t.left == 0 {
		if t.r.int() != makeTapeError {
			t.r.file.corrupt()
		}

		line, col := t.r.int(), t.r.int()

		newException(&ParseError{File: name, Line: int(line), Col: int(col), Message: t.r.text(), Lexer: true}).throw()
	}

	t.left--

	id := t.r.str()
	flags := t.r.int()
	tok := Token{kind: TokKind(flags & 0xFF), id: id, line: int(t.r.int()), col: int(t.r.int())}

	if flags&makeTapeRaw != 0 {
		tok.raw = t.r.str()
	}

	if flags&makeTapeEnd != 0 {
		tok.endRow, tok.endCol = int32(t.r.int()), int32(t.r.int())
	}

	if id != 0 {
		text := id.string()

		tok.n = len(text)

		if tok.n != 0 {
			tok.lead = text[0]
		}

		tok.backslash = tok.kind == tokString && strings.IndexByte(text, '\\') >= 0
	}

	return tok
}

type MakeSource struct {
	key  STR
	buf  *[]byte
	tape *MakeTape
	slot FactSlot
	done bool
	ends []StmtEnd
}

func (m *MakeSource) text() []byte {
	if m.buf == nil {
		return nil
	}

	return *m.buf
}

func (fs *Tree) openMakefile(key STR) MakeSource {
	if fs.store == nil {
		return MakeSource{buf: readChunksForParse(fs.readPath(key))}
	}

	r, slot, ok := fs.factFind(kindMake, key)

	if ok {
		left := r.int()

		return MakeSource{key: key, tape: &MakeTape{replaying: true, left: left, r: r}}
	}

	src := MakeSource{key: key, buf: readChunksForParse(fs.factRead(key, &slot)), slot: slot}

	if slot.keyed {
		w := factWriters.get()

		w.int(0)

		src.tape = &MakeTape{w: w}
	}

	return src
}

func (fs *Tree) closeMakefile(m *MakeSource) {
	if m.buf != nil {
		releaseParseBuf(m.buf)
	}

	if m.done && m.ends != nil {
		fs.stmtEnds.put(m.key, m.ends)
	}

	if t := m.tape; t != nil && !t.replaying {
		if m.done || t.err != nil {
			fs.factPut(&m.slot, t.finish())
		}

		factWriters.put(t.w)
	}
}

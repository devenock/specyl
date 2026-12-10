package overlay

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// filterExpr is a compiled ?(...) expression, evaluated against one candidate node.
type filterExpr interface {
	eval(current any) bool
}

type orExpr struct{ l, r filterExpr }
type andExpr struct{ l, r filterExpr }
type notExpr struct{ x filterExpr }
type existsExpr struct{ path []any } // @.a.b: true when the member exists
type compareExpr struct {
	op   string
	l, r operand
}

func (e orExpr) eval(c any) bool  { return e.l.eval(c) || e.r.eval(c) }
func (e andExpr) eval(c any) bool { return e.l.eval(c) && e.r.eval(c) }
func (e notExpr) eval(c any) bool { return !e.x.eval(c) }
func (e existsExpr) eval(c any) bool {
	_, ok := resolveRelative(c, e.path)
	return ok
}

func (e compareExpr) eval(c any) bool {
	l, lok := e.l.value(c)
	r, rok := e.r.value(c)
	if !lok || !rok {
		return e.op == "!=" && lok != rok
	}
	switch e.op {
	case "==":
		return equalValues(l, r)
	case "!=":
		return !equalValues(l, r)
	}
	lf, lnum := toFloat(l)
	rf, rnum := toFloat(r)
	if lnum && rnum {
		switch e.op {
		case "<":
			return lf < rf
		case "<=":
			return lf <= rf
		case ">":
			return lf > rf
		case ">=":
			return lf >= rf
		}
	}
	ls, lstr := l.(string)
	rs, rstr := r.(string)
	if lstr && rstr {
		switch e.op {
		case "<":
			return ls < rs
		case "<=":
			return ls <= rs
		case ">":
			return ls > rs
		case ">=":
			return ls >= rs
		}
	}
	return false
}

// operand is either @-relative (path != nil) or a literal.
type operand struct {
	path    []any
	literal any
	isPath  bool
}

func (o operand) value(c any) (any, bool) {
	if o.isPath {
		return resolveRelative(c, o.path)
	}
	return o.literal, true
}

func resolveRelative(v any, path []any) (any, bool) {
	for _, seg := range path {
		switch s := seg.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil, false
			}
			if v, ok = m[s]; !ok {
				return nil, false
			}
		case int:
			arr, ok := v.([]any)
			if !ok {
				return nil, false
			}
			i := s
			if i < 0 {
				i += len(arr)
			}
			if i < 0 || i >= len(arr) {
				return nil, false
			}
			v = arr[i]
		}
	}
	return v, true
}

func equalValues(a, b any) bool {
	if af, ok := toFloat(a); ok {
		bf, ok := toFloat(b)
		return ok && af == bf
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// parseFilter compiles the text between ?( and ).
func parseFilter(s string) (filterExpr, error) {
	fp := &filterParser{s: s}
	e, err := fp.or()
	if err != nil {
		return nil, fmt.Errorf("filter %q: %w", s, err)
	}
	fp.space()
	if fp.i != len(fp.s) {
		return nil, fmt.Errorf("filter %q: unexpected %q", s, fp.s[fp.i:])
	}
	return e, nil
}

type filterParser struct {
	s string
	i int
}

func (f *filterParser) space() {
	for f.i < len(f.s) && (f.s[f.i] == ' ' || f.s[f.i] == '\t') {
		f.i++
	}
}

func (f *filterParser) eat(tok string) bool {
	f.space()
	if strings.HasPrefix(f.s[f.i:], tok) {
		f.i += len(tok)
		return true
	}
	return false
}

func (f *filterParser) or() (filterExpr, error) {
	l, err := f.and()
	if err != nil {
		return nil, err
	}
	for f.eat("||") {
		r, err := f.and()
		if err != nil {
			return nil, err
		}
		l = orExpr{l, r}
	}
	return l, nil
}

func (f *filterParser) and() (filterExpr, error) {
	l, err := f.unary()
	if err != nil {
		return nil, err
	}
	for f.eat("&&") {
		r, err := f.unary()
		if err != nil {
			return nil, err
		}
		l = andExpr{l, r}
	}
	return l, nil
}

func (f *filterParser) unary() (filterExpr, error) {
	f.space()
	if strings.HasPrefix(f.s[f.i:], "!") && !strings.HasPrefix(f.s[f.i:], "!=") {
		f.i++
		x, err := f.unary()
		if err != nil {
			return nil, err
		}
		return notExpr{x}, nil
	}
	if f.eat("(") {
		e, err := f.or()
		if err != nil {
			return nil, err
		}
		if !f.eat(")") {
			return nil, fmt.Errorf("missing )")
		}
		return e, nil
	}
	l, err := f.operand()
	if err != nil {
		return nil, err
	}
	for _, op := range []string{"==", "!=", "<=", ">=", "<", ">"} {
		if f.eat(op) {
			r, err := f.operand()
			if err != nil {
				return nil, err
			}
			return compareExpr{op: op, l: l, r: r}, nil
		}
	}
	if !l.isPath {
		return nil, fmt.Errorf("a literal on its own is not a condition")
	}
	return existsExpr{path: l.path}, nil
}

func (f *filterParser) operand() (operand, error) {
	f.space()
	if f.i >= len(f.s) {
		return operand{}, fmt.Errorf("expected a value")
	}
	switch f.s[f.i] {
	case '@':
		f.i++
		path, err := f.relativePath()
		return operand{path: path, isPath: true}, err
	case '\'', '"':
		pp := &pathParser{s: f.s, i: f.i}
		str, err := pp.quoted()
		f.i = pp.i
		return operand{literal: str}, err
	}
	for _, kw := range []struct {
		tok string
		val any
	}{{"true", true}, {"false", false}, {"null", nil}} {
		if strings.HasPrefix(f.s[f.i:], kw.tok) {
			f.i += len(kw.tok)
			return operand{literal: kw.val}, nil
		}
	}
	start := f.i
	for f.i < len(f.s) && strings.ContainsRune("+-.0123456789eE", rune(f.s[f.i])) {
		f.i++
	}
	n, err := strconv.ParseFloat(f.s[start:f.i], 64)
	if err != nil {
		return operand{}, fmt.Errorf("unsupported value at %q", f.s[start:])
	}
	return operand{literal: n}, nil
}

// relativePath parses the .a['b'][0] part after @.
func (f *filterParser) relativePath() ([]any, error) {
	var path []any
	for f.i < len(f.s) {
		switch f.s[f.i] {
		case '.':
			f.i++
			start := f.i
			for f.i < len(f.s) && !strings.ContainsRune(".[ =!<>&|)", rune(f.s[f.i])) {
				f.i++
			}
			if f.i == start {
				return nil, fmt.Errorf("empty member name after @")
			}
			path = append(path, f.s[start:f.i])
		case '[':
			pp := &pathParser{s: f.s, i: f.i}
			st, err := pp.bracket()
			if err != nil {
				return nil, err
			}
			f.i = pp.i
			switch s := st.(type) {
			case childStep:
				path = append(path, s.name)
			case indexStep:
				path = append(path, s.i)
			default:
				return nil, fmt.Errorf("only names and indexes are supported after @")
			}
		default:
			return path, nil
		}
	}
	return path, nil
}

func sortStrings(s []string) { sort.Strings(s) }

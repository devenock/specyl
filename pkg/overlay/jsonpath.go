package overlay

import (
	"fmt"
	"strconv"
	"strings"
)

// The JSONPath subset overlays need in practice:
//
//	$                    the document root
//	.name  ['name']      a member ("name" may also be double-quoted)
//	.*  [*]              every member or element
//	[0]  [-1]            an array element
//	..name  ..*          recursive descent
//	[?(@.a == 'x')]      a filter: ==, !=, <, <=, >, >=, existence (@.a), !, && and ||
//
// Anything else is rejected with an error instead of silently matching nothing.

// node is a value in the document together with a way to replace or remove it.
type node struct {
	value  any
	set    func(any)
	remove func()
}

type step interface {
	apply(in []node) []node
}

type childStep struct{ name string }
type wildcardStep struct{}
type indexStep struct{ i int }
type descendStep struct{ next step } // ..name or ..* : next applied to the node and every descendant
type filterStep struct{ expr filterExpr }

func (s childStep) apply(in []node) []node {
	var out []node
	for _, n := range in {
		if m, ok := n.value.(map[string]any); ok {
			if v, ok := m[s.name]; ok {
				out = append(out, memberNode(m, s.name, v))
			}
		}
	}
	return out
}

func (wildcardStep) apply(in []node) []node {
	var out []node
	for _, n := range in {
		out = append(out, children(n)...)
	}
	return out
}

func (s indexStep) apply(in []node) []node {
	var out []node
	for _, n := range in {
		arr, ok := n.value.([]any)
		if !ok {
			continue
		}
		i := s.i
		if i < 0 {
			i += len(arr)
		}
		if i >= 0 && i < len(arr) {
			out = append(out, elementNode(arr, i))
		}
	}
	return out
}

func (s descendStep) apply(in []node) []node {
	var all []node
	var walk func(n node)
	walk = func(n node) {
		all = append(all, n)
		for _, c := range children(n) {
			walk(c)
		}
	}
	for _, n := range in {
		walk(n)
	}
	return s.next.apply(all)
}

func (s filterStep) apply(in []node) []node {
	var out []node
	for _, n := range in {
		for _, c := range children(n) {
			if s.expr.eval(c.value) {
				out = append(out, c)
			}
		}
	}
	return out
}

// children returns the members of an object (in sorted key order, so results
// are deterministic) or the elements of an array.
func children(n node) []node {
	switch v := n.value.(type) {
	case map[string]any:
		out := make([]node, 0, len(v))
		for _, k := range sortedKeys(v) {
			out = append(out, memberNode(v, k, v[k]))
		}
		return out
	case []any:
		out := make([]node, 0, len(v))
		for i := range v {
			out = append(out, elementNode(v, i))
		}
		return out
	}
	return nil
}

func memberNode(m map[string]any, k string, v any) node {
	return node{
		value:  v,
		set:    func(nv any) { m[k] = nv },
		remove: func() { delete(m, k) },
	}
}

// Array elements are removed by marking them; compact drops the marks once an
// action is done, so indexes stay valid while one action runs.
func elementNode(arr []any, i int) node {
	return node{
		value:  arr[i],
		set:    func(nv any) { arr[i] = nv },
		remove: func() { arr[i] = removed{} },
	}
}

type removed struct{}

// parsePath compiles a JSONPath expression into steps.
func parsePath(expr string) ([]step, error) {
	p := &pathParser{s: strings.TrimSpace(expr)}
	if !strings.HasPrefix(p.s, "$") {
		return nil, fmt.Errorf("%q: a target must start with $", expr)
	}
	p.i = 1
	var steps []step
	for p.i < len(p.s) {
		st, err := p.step()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", expr, err)
		}
		steps = append(steps, st)
	}
	return steps, nil
}

type pathParser struct {
	s string
	i int
}

func (p *pathParser) step() (step, error) {
	switch {
	case strings.HasPrefix(p.s[p.i:], ".."):
		p.i += 2
		var next step
		var err error
		if p.i < len(p.s) && p.s[p.i] == '[' {
			next, err = p.bracket()
		} else {
			next, err = p.dotted()
		}
		if err != nil {
			return nil, err
		}
		return descendStep{next: next}, nil
	case p.s[p.i] == '.':
		p.i++
		return p.dotted()
	case p.s[p.i] == '[':
		return p.bracket()
	}
	return nil, fmt.Errorf("unexpected %q at offset %d", p.s[p.i:], p.i)
}

func (p *pathParser) dotted() (step, error) {
	if p.i < len(p.s) && p.s[p.i] == '*' {
		p.i++
		return wildcardStep{}, nil
	}
	start := p.i
	for p.i < len(p.s) && p.s[p.i] != '.' && p.s[p.i] != '[' {
		p.i++
	}
	if p.i == start {
		return nil, fmt.Errorf("empty member name at offset %d", start)
	}
	return childStep{name: p.s[start:p.i]}, nil
}

func (p *pathParser) bracket() (step, error) {
	p.i++ // [
	p.skipSpace()
	if p.i >= len(p.s) {
		return nil, fmt.Errorf("unterminated [")
	}
	var st step
	switch p.s[p.i] {
	case '\'', '"':
		name, err := p.quoted()
		if err != nil {
			return nil, err
		}
		st = childStep{name: name}
	case '*':
		p.i++
		st = wildcardStep{}
	case '?':
		p.i++
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != '(' {
			return nil, fmt.Errorf("expected ( after ?")
		}
		end := p.matchingParen(p.i)
		if end < 0 {
			return nil, fmt.Errorf("unterminated filter")
		}
		fe, err := parseFilter(p.s[p.i+1 : end])
		if err != nil {
			return nil, err
		}
		p.i = end + 1
		st = filterStep{expr: fe}
	default:
		start := p.i
		for p.i < len(p.s) && (p.s[p.i] == '-' || (p.s[p.i] >= '0' && p.s[p.i] <= '9')) {
			p.i++
		}
		n, err := strconv.Atoi(p.s[start:p.i])
		if err != nil {
			return nil, fmt.Errorf("unsupported selector at offset %d (supported: 'name', *, an index, or a ?() filter)", start)
		}
		st = indexStep{i: n}
	}
	p.skipSpace()
	if p.i >= len(p.s) || p.s[p.i] != ']' {
		return nil, fmt.Errorf("expected ] at offset %d", p.i)
	}
	p.i++
	return st, nil
}

func (p *pathParser) quoted() (string, error) {
	q := p.s[p.i]
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '\\' && p.i+1 < len(p.s) {
			b.WriteByte(p.s[p.i+1])
			p.i += 2
			continue
		}
		if c == q {
			p.i++
			return b.String(), nil
		}
		b.WriteByte(c)
		p.i++
	}
	return "", fmt.Errorf("unterminated string")
}

func (p *pathParser) skipSpace() {
	for p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
}

// matchingParen returns the index of the ) closing the ( at open, skipping quoted strings.
func (p *pathParser) matchingParen(open int) int {
	depth := 0
	for i := open; i < len(p.s); i++ {
		switch p.s[i] {
		case '\'', '"':
			q := p.s[i]
			for i++; i < len(p.s) && p.s[i] != q; i++ {
				if p.s[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}

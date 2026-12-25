package expression

import (
	"fmt"
	"strconv"
	"strings"
)

// DataProvider вычисляет триггерную функцию для элемента данных.
type DataProvider interface {
	Function(host, itemKey, function string, params []string) (float64, error)
}

type Node interface {
	Eval(p DataProvider) (float64, error)
}

// FuncNode — ссылка вида {host:item.function(params)}.
type FuncNode struct {
	Host     string
	ItemKey  string
	Function string
	Params   []string
}

func (n FuncNode) Eval(p DataProvider) (float64, error) {
	return p.Function(n.Host, n.ItemKey, n.Function, n.Params)
}

type NumLit struct{ V float64 }

func (n NumLit) Eval(DataProvider) (float64, error) { return n.V, nil }

// BinaryOp — арифметическая операция или сравнение.
type BinaryOp struct {
	Op   string
	L, R Node
}

func (n BinaryOp) Eval(p DataProvider) (float64, error) {
	l, err := n.L.Eval(p)
	if err != nil {
		return 0, err
	}
	r, err := n.R.Eval(p)
	if err != nil {
		return 0, err
	}
	switch n.Op {
	case "+":
		return l + r, nil
	case "-":
		return l - r, nil
	case "*":
		return l * r, nil
	case "/":
		if r == 0 {
			return 0, fmt.Errorf("division by zero")
		}
		return l / r, nil
	case ">":
		return boolNum(l > r), nil
	case "<":
		return boolNum(l < r), nil
	case ">=":
		return boolNum(l >= r), nil
	case "<=":
		return boolNum(l <= r), nil
	case "=", "==":
		return boolNum(l == r), nil
	case "<>", "!=":
		return boolNum(l != r), nil
	}
	return 0, fmt.Errorf("unknown operator %q", n.Op)
}

// LogicalOp — операция and/or (истина — любое ненулевое значение).
type LogicalOp struct {
	Op   string
	L, R Node
}

func (n LogicalOp) Eval(p DataProvider) (float64, error) {
	l, err := n.L.Eval(p)
	if err != nil {
		return 0, err
	}
	switch n.Op {
	case "and":
		if l == 0 {
			return 0, nil
		}
		r, err := n.R.Eval(p)
		if err != nil {
			return 0, err
		}
		return boolNum(r != 0), nil
	case "or":
		if l != 0 {
			return 1, nil
		}
		r, err := n.R.Eval(p)
		if err != nil {
			return 0, err
		}
		return boolNum(r != 0), nil
	}
	return 0, fmt.Errorf("unknown logical operator %q", n.Op)
}

// UnaryOp — унарный минус или not.
type UnaryOp struct {
	Op    string
	Child Node
}

func (n UnaryOp) Eval(p DataProvider) (float64, error) {
	v, err := n.Child.Eval(p)
	if err != nil {
		return 0, err
	}
	switch n.Op {
	case "-":
		return -v, nil
	case "not":
		return boolNum(v == 0), nil
	}
	return 0, fmt.Errorf("unknown unary operator %q", n.Op)
}

func boolNum(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// CollectFuncs обходит AST и возвращает все ссылки на функции.
func CollectFuncs(n Node) []FuncNode {
	var out []FuncNode
	var walk func(Node)
	walk = func(n Node) {
		switch v := n.(type) {
		case FuncNode:
			out = append(out, v)
		case BinaryOp:
			walk(v.L)
			walk(v.R)
		case LogicalOp:
			walk(v.L)
			walk(v.R)
		case UnaryOp:
			walk(v.Child)
		}
	}
	walk(n)
	return out
}

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNum
	tokFunc
	tokLParen
	tokRParen
	tokOp
	tokAnd
	tokOr
	tokNot
)

type token struct {
	kind tokenKind
	text string
}

func tokenize(s string) ([]token, error) {
	var toks []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			toks = append(toks, token{tokLParen, "("})
			i++
		case c == ')':
			toks = append(toks, token{tokRParen, ")"})
			i++
		case c == '{':
			end := strings.IndexByte(s[i+1:], '}')
			if end < 0 {
				return nil, fmt.Errorf("unclosed '{'")
			}
			end += i + 1
			toks = append(toks, token{tokFunc, s[i : end+1]})
			i = end + 1
		case isDigit(c) || (c == '.' && i+1 < len(s) && isDigit(s[i+1])):
			j := i
			for j < len(s) && (isDigit(s[j]) || s[j] == '.') {
				j++
			}
			toks = append(toks, token{tokNum, s[i:j]})
			i = j
		case isAlpha(c):
			j := i
			for j < len(s) && (isAlpha(s[j]) || isDigit(s[j]) || s[j] == '_') {
				j++
			}
			word := s[i:j]
			switch strings.ToLower(word) {
			case "and":
				toks = append(toks, token{tokAnd, word})
			case "or":
				toks = append(toks, token{tokOr, word})
			case "not":
				toks = append(toks, token{tokNot, word})
			default:
				return nil, fmt.Errorf("unexpected token %q", word)
			}
			i = j
		default:
			// операторы (не более 2 символов)
			op := ""
			if i+1 < len(s) {
				two := s[i : i+2]
				switch two {
				case ">=", "<=", "<>", "==", "!=":
					op = two
				}
			}
			if op == "" {
				switch c {
				case '>', '<', '=', '+', '-', '*', '/':
					op = string(c)
				}
			}
			if op == "" {
				return nil, fmt.Errorf("unexpected character %q", string(c))
			}
			toks = append(toks, token{tokOp, op})
			i += len(op)
		}
	}
	toks = append(toks, token{tokEOF, ""})
	return toks, nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

type parser struct {
	toks []token
	pos  int
}

// Parse разбирает выражение триггера в AST.
func Parse(s string) (Node, error) {
	toks, err := tokenize(s)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q", p.peek().text)
	}
	return n, nil
}

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token { t := p.toks[p.pos]; p.pos++; return t }

func (p *parser) parseOr() (Node, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = LogicalOp{Op: "or", L: left, R: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Node, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = LogicalOp{Op: "and", L: left, R: right}
	}
	return left, nil
}

func (p *parser) parseNot() (Node, error) {
	if p.peek().kind == tokNot {
		p.next()
		child, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return UnaryOp{Op: "not", Child: child}, nil
	}
	return p.parseComparison()
}

func (p *parser) parseComparison() (Node, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tokOp {
		op := p.peek().text
		switch op {
		case ">", "<", ">=", "<=", "=", "==", "<>", "!=":
			p.next()
			right, err := p.parseAdditive()
			if err != nil {
				return nil, err
			}
			return BinaryOp{Op: op, L: left, R: right}, nil
		}
	}
	return left, nil
}

func (p *parser) parseAdditive() (Node, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOp && (p.peek().text == "+" || p.peek().text == "-") {
		op := p.next().text
		right, err := p.parseMultiplicative()
		if err != nil {
			return nil, err
		}
		left = BinaryOp{Op: op, L: left, R: right}
	}
	return left, nil
}

func (p *parser) parseMultiplicative() (Node, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOp && (p.peek().text == "*" || p.peek().text == "/") {
		op := p.next().text
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = BinaryOp{Op: op, L: left, R: right}
	}
	return left, nil
}

func (p *parser) parseUnary() (Node, error) {
	if p.peek().kind == tokOp && (p.peek().text == "-" || p.peek().text == "+") {
		op := p.next().text
		if op == "+" {
			return p.parseUnary()
		}
		child, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return UnaryOp{Op: "-", Child: child}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.peek()
	switch t.kind {
	case tokNum:
		p.next()
		v, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, err
		}
		return NumLit{V: v}, nil
	case tokFunc:
		p.next()
		return parseFuncRef(strings.TrimSuffix(strings.TrimPrefix(t.text, "{"), "}"))
	case tokLParen:
		p.next()
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("expected ')', got %q", p.peek().text)
		}
		p.next()
		return n, nil
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}

// parseFuncRef разбирает "host:key.function(params)".
func parseFuncRef(content string) (FuncNode, error) {
	colon := strings.IndexByte(content, ':')
	if colon <= 0 || colon == len(content)-1 {
		return FuncNode{}, fmt.Errorf("invalid function reference %q", content)
	}
	host := content[:colon]
	rest := content[colon+1:]

	open := strings.IndexByte(rest, '(')
	if open < 0 {
		if strings.Contains(rest, ")") {
			return FuncNode{}, fmt.Errorf("unexpected closing parenthesis")
		}
		// Функция не указана; по умолчанию last().
		return FuncNode{Host: host, ItemKey: rest, Function: "last"}, nil
	}
	closeIdx := strings.LastIndexByte(rest, ')')
	if closeIdx != len(rest)-1 || closeIdx <= open {
		return FuncNode{}, fmt.Errorf("unclosed function in %q", content)
	}

	funcPart := rest[:open]
	dot := strings.LastIndexByte(funcPart, '.')
	if dot <= 0 {
		return FuncNode{}, fmt.Errorf("missing key/function separator in %q", content)
	}

	key := funcPart[:dot]
	fn := funcPart[dot+1:]
	if fn == "" {
		return FuncNode{}, fmt.Errorf("missing function name")
	}

	var params []string
	raw := rest[open+1 : closeIdx]
	if raw != "" {
		for _, p := range strings.Split(raw, ",") {
			params = append(params, strings.TrimSpace(p))
		}
	}

	if _, err := ParseWindow(fn, params); err != nil {
		return FuncNode{}, err
	}
	return FuncNode{Host: host, ItemKey: key, Function: fn, Params: params}, nil
}

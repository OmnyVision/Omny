package poller

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// maxCalcTokens — максимальное число токенов выражения (защита от переполнения).
const maxCalcTokens = 256

// maxCalcFuncs — максимальное число вызовов last() в выражении.
const maxCalcFuncs = 64

// CalculatedCollector реализует тип элемента 15 (calculated).
// Выражение задаётся в params.expression, например: "last(system.cpu.util) * 2".
// Функция last(key) берёт последнее значение элемента с ключом key на том же хосте.
type CalculatedCollector struct {
	reader HistoryReader
}

func NewCalculatedCollector(reader HistoryReader) *CalculatedCollector {
	return &CalculatedCollector{reader: reader}
}

func (c *CalculatedCollector) Type() int { return model.ItemTypeCalculated }

func (c *CalculatedCollector) Collect(ctx context.Context, item model.Item, _ model.Host) (CollectResult, error) {
	expr, _ := item.Params["expression"].(string)
	if strings.TrimSpace(expr) == "" {
		return CollectResult{ErrorClass: "config"}, errors.New("calculated item requires params.expression")
	}

	val, err := c.eval(ctx, item, expr)
	if err != nil {
		return CollectResult{ErrorClass: "eval"}, err
	}
	return CollectResult{
		Value:     strconv.FormatFloat(val, 'f', -1, 64),
		ValueType: model.ValueTypeFloat,
		Timestamp: time.Now().Unix(),
	}, nil
}

// eval вычисляет выражение, разрешая last(key) через историю.
func (c *CalculatedCollector) eval(ctx context.Context, item model.Item, expr string) (float64, error) {
	p := &calcParser{src: expr, ctx: ctx, item: item, c: c}
	if err := p.lex(); err != nil {
		return 0, err
	}
	v, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	if p.peek().kind != "eof" {
		return 0, fmt.Errorf("unexpected token %q", p.peek().text)
	}
	return v, nil
}

// lastValue возвращает последнее значение элемента с ключом key на хосте item.HostID.
func (c *CalculatedCollector) lastValue(ctx context.Context, item model.Item, key string) (float64, error) {
	items, err := c.reader.ListItems(ctx)
	if err != nil {
		return 0, err
	}
	var target *model.Item
	for i := range items {
		if items[i].HostID == item.HostID && items[i].Key == key {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return 0, fmt.Errorf("item %q not found on host", key)
	}
	now := time.Now().Unix()
	values, err := c.reader.QueryHistory(ctx, []uint64{target.ItemID}, now-3600, now)
	if err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return 0, fmt.Errorf("no data for %q", key)
	}
	return strconv.ParseFloat(values[len(values)-1].Value, 64)
}

// --- мини-парсер выражений ---

type calcToken struct {
	kind string // num | op | func | lparen | rparen | eof
	text string
}

type calcParser struct {
	src   string
	toks  []calcToken
	pos   int
	ctx   context.Context
	item  model.Item
	c     *CalculatedCollector
	funcs int
}

func (p *calcParser) lex() error {
	s := p.src
	for i := 0; i < len(s); {
		if len(p.toks) >= maxCalcTokens {
			return errors.New("calculated expression too long")
		}
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			i++
		case c == '(':
			p.toks = append(p.toks, calcToken{"lparen", "("})
			i++
		case c == ')':
			p.toks = append(p.toks, calcToken{"rparen", ")"})
			i++
		case c == '+' || c == '-' || c == '*' || c == '/':
			p.toks = append(p.toks, calcToken{"op", string(c)})
			i++
		case c >= '0' && c <= '9' || c == '.':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				j++
			}
			p.toks = append(p.toks, calcToken{"num", s[i:j]})
			i = j
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9' || s[j] == '_' || s[j] == '.') {
				j++
			}
			p.toks = append(p.toks, calcToken{"func", s[i:j]})
			i = j
		default:
			p.toks = append(p.toks, calcToken{"op", string(c)})
			i++
		}
	}
	p.toks = append(p.toks, calcToken{"eof", ""})
	return nil
}

func (p *calcParser) peek() calcToken { return p.toks[p.pos] }
func (p *calcParser) next() calcToken { t := p.toks[p.pos]; p.pos++; return t }

func (p *calcParser) parseExpr() (float64, error) {
	l, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for p.peek().kind == "op" && (p.peek().text == "+" || p.peek().text == "-") {
		op := p.next().text
		r, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if op == "+" {
			l += r
		} else {
			l -= r
		}
	}
	return l, nil
}

func (p *calcParser) parseTerm() (float64, error) {
	l, err := p.parseFactor()
	if err != nil {
		return 0, err
	}
	for p.peek().kind == "op" && (p.peek().text == "*" || p.peek().text == "/") {
		op := p.next().text
		r, err := p.parseFactor()
		if err != nil {
			return 0, err
		}
		if op == "*" {
			l *= r
		} else {
			if r == 0 {
				return 0, errors.New("division by zero")
			}
			l /= r
		}
	}
	return l, nil
}

func (p *calcParser) parseFactor() (float64, error) {
	t := p.peek()
	switch t.kind {
	case "num":
		p.next()
		return strconv.ParseFloat(t.text, 64)
	case "op":
		if t.text == "-" {
			p.next()
			v, err := p.parseFactor()
			return -v, err
		}
		return 0, fmt.Errorf("unexpected operator %q", t.text)
	case "lparen":
		p.next()
		v, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		if p.peek().kind != "rparen" {
			return 0, errors.New("expected ')'")
		}
		p.next()
		return v, nil
	case "func":
		p.next()
		name := t.text
		if name != "last" {
			return 0, fmt.Errorf("unsupported function %q", name)
		}
		p.funcs++
		if p.funcs > maxCalcFuncs {
			return 0, errors.New("too many last() calls in expression")
		}
		if p.peek().kind != "lparen" {
			return 0, errors.New("expected '(' after last")
		}
		p.next()
		// читаем ключ до закрывающей скобки
		var key strings.Builder
		for p.peek().kind != "rparen" && p.peek().kind != "eof" {
			key.WriteString(p.next().text)
		}
		if p.peek().kind != "rparen" {
			return 0, errors.New("expected ')'")
		}
		p.next()
		return p.c.lastValue(p.ctx, p.item, strings.TrimSpace(key.String()))
	}
	return 0, fmt.Errorf("unexpected token %q", t.text)
}
